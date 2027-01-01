package obj

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Starts returns the functions that the file has run at startup, in their
// order. If clang has one for each global, these are listed, and not the one
// that calls them. It is false if they can't be told apart.
func (f *File) Starts() (out []*Atom, ok bool) {
	add := func(a *Atom) {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	hooks, ok := f.hooks()
	for _, h := range hooks {
		calls := h.calls()
		if !all(h.Name()) || !slices.ContainsFunc(calls, single) {
			add(h)
			continue
		}
		for _, c := range calls {
			add(c)
		}
	}
	return out, ok
}

// Merged reports whether the compiler puts what sets up a file's globals into
// one function.
func (f *File) Merged() bool {
	fns, _ := f.Starts()
	return slices.ContainsFunc(fns, func(a *Atom) bool { return IsStartup(a.Name()) && !single(a) })
}

// all reports whether a function sets up all globals of a file or module.
func all(name string) bool {
	n := strings.TrimLeft(name, "_")
	return strings.HasPrefix(n, "GLOBAL__") || strings.HasPrefix(n, "ZGIW")
}

// single reports whether a function sets up only one global.
func single(a *Atom) bool {
	return strings.HasPrefix(strings.TrimLeft(a.Name(), "_"), "cxx_global_var_init")
}

// hooks returns the functions of the file that the loader calls at startup.
func (f *File) hooks() (out []*Atom, ok bool) {
	ok = true
	for _, s := range f.startup() {
		if s.Atom != nil && !registers(s.Atom) && !instruments(s.Atom.Name()) && !onlyModules(s.Atom) {
			ok = ok && s.Off == 0
			out = append(out, s.Atom)
		}
	}
	return out, ok
}

// onlyModules reports whether a function has nothing but the modules that a
// file imports set up. Each of them also does that by itself.
func onlyModules(a *Atom) bool {
	some := empty(a)
	for _, r := range a.Relocs {
		switch n := strings.TrimLeft(r.Sym.Name, "_"); {
		case strings.HasPrefix(n, "ZGIW") && a.Calls(r):
			some = true
		case strings.HasSuffix(n, "in_chrg"):
		case r.Sym.Atom != nil && r.Sym.Atom != a && a.Calls(r) && IsStartup(r.Sym.Atom.Name()) && onlyModules(r.Sym.Atom):
			some = true
		default:
			return false
		}
	}
	return some
}

// empty reports whether a module has nothing to set up, which clang writes a
// function for.
func empty(a *Atom) bool {
	if !strings.HasPrefix(strings.TrimLeft(a.Name(), "_"), "ZGIW") || len(a.Relocs) > 0 {
		return false
	}
	calls := driver(slices.Clone(a.Data), 0)
	return calls != nil && len(calls) == 0 || string(a.Data) == "\xc0\x03\x5f\xd6" // ret on arm64
}

// Elsewhere returns the functions of other files that this one has run at
// startup.
func (f *File) Elsewhere() []string {
	var out []string
	for _, s := range f.startup() {
		if s.Atom == nil {
			out = append(out, s.Name)
		}
	}
	return out
}

func (f *File) startup() []*Sym {
	var lists []*Atom
	for _, a := range f.Atoms {
		if a.Kind == Init && !a.AtExit() {
			lists = append(lists, a)
		}
	}
	// .init_array.00101 comes before .init_array.00102, and .init_array last.
	slices.SortStableFunc(lists, func(a, b *Atom) int { return cmp.Compare(a.Section+"~", b.Section+"~") })
	var out []*Sym
	for _, a := range lists {
		out = append(out, a.targets()...)
	}
	return out
}

// registers reports whether a function only registers functions that run at
// exit. clang has it for macOS, which has no list of them.
func registers(a *Atom) bool {
	return strings.HasPrefix(strings.TrimLeft(a.Name(), "_"), "GLOBAL_init_")
}

// AtExit reports whether an atom of kind Init lists functions that run at exit.
func (a *Atom) AtExit() bool {
	return strings.HasPrefix(a.Section, ".fini") || strings.HasPrefix(a.Section, ".dtors")
}

// Exits returns the functions with the attribute destructor, and others that
// the loader calls at exit.
func (f *File) Exits() []string {
	var out []string
	for _, a := range f.Atoms {
		switch {
		case a.Kind == Init && a.AtExit():
			for _, s := range a.targets() {
				out = append(out, s.Name)
			}
		case registers(a):
			for _, s := range a.targets() {
				if s.Atom != nil && s.Atom.Kind == Text && !slices.Contains(out, s.Name) {
					out = append(out, s.Name)
				}
			}
		}
	}
	return out
}

func (a *Atom) targets() []*Sym {
	rs := slices.Clone(a.Relocs)
	slices.SortStableFunc(rs, func(a, b Reloc) int { return cmp.Compare(a.Off, b.Off) })
	var out []*Sym
	for _, r := range rs {
		s := &Sym{Name: r.Sym.Name, Atom: r.Sym.Atom, Off: uint64(int64(r.Sym.Off) + r.Add)}
		if s.Atom != nil {
			s.Name = s.Atom.Name()
		}
		out = append(out, s)
	}
	return out
}

func (a *Atom) calls() []*Atom {
	var out []*Atom
	for _, r := range a.Relocs {
		if t := r.Sym.Atom; t != nil && r.Kind.Call() && IsStartup(t.Name()) {
			out = append(out, t)
		}
	}
	return out
}

func (k RelocKind) Call() bool { return k == Call32 || k == Call26 }

// Calls reports whether a reference is a call of or a jump to that function.
// Where it is in the same file, or with -fno-plt, only the code shows it.
func (a *Atom) Calls(r Reloc) bool {
	switch {
	case r.Kind == PCRel32:
		return a.Kind == Text && r.Off > 0 && a.Data[r.Off-1]&0xfe == 0xe8
	case r.Kind == GOTPCRel32:
		return a.Kind == Text && r.Off > 1 && a.Data[r.Off-2] == 0xff && (a.Data[r.Off-1] == 0x15 || a.Data[r.Off-1] == 0x25)
	}
	return r.Kind.Call()
}

// Priority returns the init_priority of a startup function: those with a low
// one run first, and those without one last.
func (f *File) Priority(a *Atom) int {
	for _, l := range f.Atoms {
		if l.Kind != Init || l.AtExit() || !slices.ContainsFunc(l.Relocs, func(r Reloc) bool { return r.Sym.Atom == a }) {
			continue
		}
		if n, err := strconv.Atoi(l.Section[strings.LastIndexByte(l.Section, '.')+1:]); err == nil {
			return n
		}
	}
	return 65535
}

// StartKey tells a file's startup functions apart: by content where the
// compiler numbers them. Modules that are set up first aren't a part of that.
func (f *File) StartKey(a *Atom) string {
	if !IsStartup(a.Name()) {
		return "name " + a.Name()
	}
	var own []*Atom
	for _, r := range a.Relocs {
		t := r.Sym.Atom
		if t == nil || !IsStartup(t.Name()) || !a.Calls(r) {
			return f.Fingerprint(a)
		}
		if !onlyModules(t) {
			own = append(own, t)
		}
	}
	if len(own) == 1 {
		return f.StartKey(own[0])
	}
	return f.Fingerprint(a)
}

// splitStartup makes an atom of each startup function. clang puts them all in
// one section, where they refer to each other without relocations.
func (f *File) splitStartup(whole *Atom) {
	var syms []*Sym
	for _, s := range f.Defs {
		if s.Atom == whole {
			syms = append(syms, s)
		}
	}
	slices.SortFunc(syms, func(a, b *Sym) int { return cmp.Compare(a.Off, b.Off) })
	var at []uint64
	for _, s := range syms {
		if len(at) > 0 && at[len(at)-1] == s.Off {
			continue
		}
		// What destroys an array goes with what sets it up and refers to it.
		if from, ok := whole.mention(s.Off, f.arm64); ok && strings.HasPrefix(s.Name, "__cxx_global_array_dtor") {
			if from < at[len(at)-1] {
				return
			}
			continue
		}
		at = append(at, s.Off)
	}
	if len(at) < 2 || at[0] != 0 {
		return
	}
	data := slices.Clone(whole.Data)
	var calls []Reloc
	for i, from := range at {
		if !slices.ContainsFunc(syms, func(s *Sym) bool { return s.Off == from && all(s.Name) }) {
			continue
		}
		to := whole.Size
		if i+1 < len(at) {
			to = at[i+1]
		}
		rs := driver(data[:to], from)
		if f.arm64 {
			rs = driverARM(data[:to], from)
		}
		if rs == nil {
			return
		}
		calls = append(calls, slices.DeleteFunc(rs, func(r Reloc) bool {
			return slices.ContainsFunc(whole.Relocs, func(o Reloc) bool { return o.Off == r.Off })
		})...)
	}
	parts := make([]*Atom, len(at))
	for i, from := range at {
		to := whole.Size
		if i+1 < len(at) {
			to = at[i+1]
		}
		parts[i] = &Atom{Section: whole.Section, Kind: whole.Kind, Align: whole.Align, Size: to - from, Data: data[from:to:to]}
	}
	find := func(off uint64) (*Atom, uint64) {
		i, ok := slices.BinarySearch(at, off)
		if !ok {
			i--
		}
		return parts[i], off - at[i]
	}
	for _, r := range calls {
		r.Sym.Atom, r.Sym.Off = find(r.Sym.Off)
		whole.Relocs = append(whole.Relocs, r)
	}
	for _, r := range whole.Relocs {
		a, off := find(r.Off)
		r.Off = off
		a.Relocs = append(a.Relocs, r)
	}
	for _, s := range f.Defs {
		if s.Atom != whole {
			continue
		}
		if s.Atom, s.Off = find(s.Off); s.Off == 0 {
			s.Atom.Names = append(s.Atom.Names, s)
		}
	}
	// What is left refers to the section and a place in it.
	move := func(rs []Reloc, code bool) {
		for i, r := range rs {
			if r.Sym == nil || r.Sym.Atom != whole {
				continue
			}
			end := int64(0)
			if code && (r.Kind == PCRel32 || r.Kind == Call32) {
				end = -4
			}
			a, off := find(uint64(int64(r.Sym.Off) + r.Add - end))
			rs[i].Sym, rs[i].Add = &Sym{Atom: a, Off: off}, end
		}
	}
	i := slices.Index(f.Atoms, whole)
	f.Atoms = slices.Replace(f.Atoms, i, i+1, parts...)
	for _, a := range f.Atoms {
		move(a.Relocs, true)
	}
	frames := f.Frames[whole]
	delete(f.Frames, whole)
	for _, fr := range frames {
		move(fr.FDE.Relocs, false)
		for _, r := range fr.FDE.Relocs {
			if r.Off == 8 {
				fr.Func = r.Sym.Atom
			}
		}
		f.Frames[fr.Func] = append(f.Frames[fr.Func], fr)
	}
}

// mention finds the code before a place in the atom that takes its address,
// without a relocation.
func (a *Atom) mention(to uint64, arm bool) (from uint64, ok bool) {
	if arm {
		i := slices.IndexFunc(a.Relocs, func(r Reloc) bool {
			return r.Kind == Page21 && r.Sym != nil && r.Sym.Atom == a && r.Sym.Off+uint64(r.Add) == to
		})
		if i < 0 {
			return 0, false
		}
		return a.Relocs[i].Off, true
	}
	for i := uint64(0); i+7 <= min(to, uint64(len(a.Data))); i++ {
		b := a.Data[i:]
		if (b[0] == 0x48 || b[0] == 0x4c) && b[1] == 0x8d && b[2]&0xc7 == 5 && i+7+uint64(le.Uint32(b[3:])) == to {
			return i, true
		}
	}
	return 0, false
}

// driver finds the calls in a function that only calls others, one after the
// other, and clears their targets. It returns nil for any other function.
func driver(b []byte, i uint64) []Reloc {
	skip := func(code string) bool {
		ok := i <= uint64(len(b)) && strings.HasPrefix(string(b[i:]), code)
		if ok {
			i += uint64(len(code))
		}
		return ok
	}
	calls := []Reloc{}
	call := func(op string, size uint64) bool {
		if uint64(len(b)) < i+1+size || !skip(op) {
			return false
		}
		to := uint64(int64(int8(b[i])))
		if size == 4 {
			to = uint64(int64(int32(le.Uint32(b[i:]))))
		}
		calls = append(calls, Reloc{Off: i, Kind: Call32, Sym: &Sym{Off: i + size + to}, Add: -4})
		clear(b[i : i+size])
		i += size
		return true
	}
	skip("\xf3\x0f\x1e\xfa")
	pop := ""
	if skip("\x55\x48\x89\xe5") {
		pop = "\x5d"
	} else if skip("\x50") {
		pop = "\x58"
	}
	once, done := skip("\x80\x3d"), uint64(0) // a module does it only once
	if once {
		if i += 5; uint64(len(b)) < i+6 {
			return nil
		}
		if skip("\x75") {
			done = i + 1 + uint64(b[i])
			i++
		} else if skip("\x0f\x85") {
			done = i + 4 + uint64(le.Uint32(b[i:]))
			i += 4
		}
		if !skip("\xc6\x05") {
			return nil
		}
		i += 5
	}
	for call("\xe8", 4) {
	}
	if once && i != done || !skip(pop) || !skip("\xc3") && !call("\xe9", 4) && !call("\xeb", 1) {
		return nil
	}
	return calls
}

// driverARM is driver for arm64.
func driverARM(b []byte, i uint64) []Reloc {
	skip := func(code uint32) bool {
		ok := i+4 <= uint64(len(b)) && le.Uint32(b[i:]) == code
		if ok {
			i += 4
		}
		return ok
	}
	calls := []Reloc{}
	call := func(op uint32) bool {
		if i+4 > uint64(len(b)) || le.Uint32(b[i:])>>26 != op {
			return false
		}
		to := i + uint64(int64(int32(le.Uint32(b[i:])<<6)>>4))
		calls = append(calls, Reloc{Off: i, Kind: Call26, Sym: &Sym{Off: to}})
		le.PutUint32(b[i:], op<<26)
		i += 4
		return true
	}
	signed := skip(0xd503233f) // paciasp
	if !signed {
		skip(0xd503245f) // bti c
	}
	framed := skip(0xa9bf7bfd) // stp x29, x30, [sp, #-16]!
	if framed {
		skip(0x910003fd) // mov x29, sp
	}
	like := func(mask, code uint32) bool {
		return i+4 <= uint64(len(b)) && le.Uint32(b[i:])&mask == code && skip(le.Uint32(b[i:]))
	}
	done := uint64(0)                 // a module does it only once
	if like(0x9f000000, 0x90000000) { // adrp
		if !like(0xffc00000, 0x39400000) || !like(0x7f000000, 0x35000000) { // ldrb, cbnz
			return nil
		}
		done = i - 4 + uint64(le.Uint32(b[i-4:])>>5&0x7ffff)*4
		skip(0x14000001)                           // b to the next one
		mov := like(0xffffffe0, 0x52800020)        // of 1
		like(0x9f000000, 0x90000000)               // adrp
		if !mov || !like(0xffc00000, 0x39000000) { // strb
			return nil
		}
	}
	for call(0x25) {
	}
	if done != 0 {
		if i+4 == done {
			skip(0x14000001)
		}
		if i != done {
			return nil
		}
	}
	if framed && !skip(0xa8c17bfd) || signed && !skip(0xd50323bf) || !skip(0xd65f03c0) && !call(5) {
		return nil
	}
	return calls
}
