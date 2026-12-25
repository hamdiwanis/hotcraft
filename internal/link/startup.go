package link

import (
	"cmp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// hook is a pointer in one of the sections that have functions called at the
// start or the end.
type hook struct {
	section string
	group   string
	name    string
	atom    *obj.Atom // nil if another file has the function
	off     uint64    // of the function: clang puts several in one section
}

// starts reports whether it runs at the start, after the libraries' own.
func (h hook) starts() bool {
	return h.section == "__mod_init_func" || h.section == "__init_offsets" || strings.HasPrefix(h.section, ".init_array")
}

// unnamed reports whether the compiler made the function and its name.
func (h hook) unnamed() bool { return obj.IsStartup(h.name) }

func (h hook) same(f *obj.File, o hook, of *obj.File) bool {
	if h.section != o.section || h.group != o.group || h.unnamed() != o.unnamed() {
		return false
	}
	if h.unnamed() && h.atom != nil && o.atom != nil {
		return h.off == o.off && f.Fingerprint(h.atom) == of.Fingerprint(o.atom)
	}
	return h.name == o.name
}

func hooks(f *obj.File) []hook {
	var out []hook
	for _, a := range f.Atoms {
		if a.Kind != obj.Init && !strings.HasPrefix(a.Section, ".preinit_array") {
			continue
		}
		rs := slices.Clone(a.Relocs)
		slices.SortStableFunc(rs, func(a, b obj.Reloc) int { return cmp.Compare(a.Off, b.Off) })
		for _, r := range rs {
			h := hook{section: a.Section, group: a.Group, name: r.Sym.Name, atom: r.Sym.Atom, off: r.Sym.Off + uint64(r.Add)}
			if h.name == "" && h.atom != nil {
				for n, s := range f.Defs {
					if s.Atom == h.atom && s.Off == h.off {
						h.name = n
					}
				}
			}
			out = append(out, h)
		}
	}
	return out
}

// hooked finds the hooks that count of each unit. clang gives the initial value
// of a template's static a hook in a group, and only the first file with it
// has it in the program.
func (w *whole) hooked() {
	was, is := map[string][]int{}, map[string][]int{}
	for i, u := range w.units {
		w.was, w.is = append(w.was, hooks(u.Built)), append(w.is, hooks(u.Latest))
		for _, h := range w.was[i] {
			was[h.group] = append(was[h.group], i)
		}
		for _, h := range w.is[i] {
			is[h.group] = append(is[h.group], i)
		}
	}
	runs := map[uint64]bool{}
	for _, e := range w.held.Startup {
		runs[e.Addr] = true
	}
	had := map[string]int{}
	keep := func(all [][]hook, owner func(h hook, u int) bool) {
		for u := range all {
			all[u] = slices.DeleteFunc(all[u], func(h hook) bool { return h.group != "" && !owner(h, u) })
		}
	}
	keep(w.was, func(h hook, u int) bool {
		k := w.table(w.units[u].Source, false)[h.name]
		if k == nil || !runs[k.Addr] {
			return false
		}
		had[h.group] = u
		return true
	})
	has := map[string]int{}
	for g, us := range is {
		if g == "" {
			continue
		}
		if u, ok := had[g]; ok && slices.Equal(us, was[g]) {
			has[g] = u
			continue
		}
		has[g] = us[0]
		for _, u := range us[1:] {
			first, known := w.before(u, has[g])
			if !known && u != has[g] {
				w.unordered(u)
			}
			if first {
				has[g] = u
			}
		}
	}
	keep(w.is, func(h hook, u int) bool { return has[h.group] == u })
}

// anchor is a place in the order of the executable's startup functions.
type anchor struct {
	section string
	at      *Known
	index   int
	named   bool // it's a function of the source, which others may call too
}

// anchors returns those of a unit. It reports false if they don't match what
// the unit's object has. gcc names its startup function after a variable or
// after the file, depending on the options.
func (w *whole) anchors(u int) ([]anchor, bool) {
	src := w.units[u].Source
	section, named := map[string]string{}, map[uint64]string{}
	var made []string // sections of the functions that the compiler made, in the order a linker has them
	for _, h := range w.was[u] {
		switch {
		case !h.starts():
		case h.unnamed():
			section[h.name] = h.section
			made = append(made, h.section)
		case h.atom != nil:
			if k := w.find(src, h.atom); k != nil {
				named[k.Addr] = h.section
			}
		}
	}
	slices.SortStableFunc(made, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(a, b)) // those with a priority come first
	})
	names := map[uint64]string{}
	for n, k := range w.table(src, false) {
		if obj.IsStartup(n) {
			names[k.Addr] = n
		}
	}
	var out []anchor
	other := 0
	for i, e := range w.held.Startup {
		if s, ok := named[e.Addr]; ok {
			out = append(out, anchor{s, nil, i, true})
		} else if n, ok := names[e.Addr]; ok {
			if section[n] == "" {
				other++
			}
			out = append(out, anchor{section[n], w.table(src, false)[n], i, false})
		}
	}
	if other == 0 {
		return out, true
	}
	if other != len(made) || len(named) > 0 {
		return out, false
	}
	for i := range out {
		out[i].section = made[i]
	}
	return out, true
}

// run is what runs at startup in place of one of the executable's functions,
// in this order.
type run struct {
	at    *Known
	funcs []call
}

type call struct {
	pl  *place
	off uint64
}

func (w *whole) call(u int, h hook) call {
	return call{w.load(w.units[u].Latest, w.units[u].Source, h.atom), h.off}
}

// startup replaces the startup code of the units where it changed. A unit's
// functions run where its old ones did, among those of the others.
func (w *whole) startup() {
	var fresh []int // units that had no startup code
	for u := range w.units {
		if !w.starts[u] {
			continue
		}
		src := w.units[u].Source
		was, is := w.was[u], w.is[u]
		named := func(h hook) bool { return !h.unnamed() || h.atom == nil || !h.starts() }
		pick := func(all []hook) []hook {
			return slices.DeleteFunc(slices.Clone(all), func(h hook) bool { return !named(h) })
		}
		if !slices.EqualFunc(pick(was), pick(is), func(a, b hook) bool { return a.same(w.units[u].Built, b, w.units[u].Latest) }) {
			w.reason("the functions that run at the start or the end changed in %s", src)
			continue
		}
		at, ok := w.anchors(u)
		if !ok || slices.ContainsFunc(at, func(a anchor) bool { return a.named }) {
			w.reason("the startup code of %s changed, and its order isn't clear", src)
			continue
		}
		funcs := map[string][]call{}
		for _, h := range is {
			if !named(h) {
				funcs[h.section] = append(funcs[h.section], w.call(u, h))
			}
		}
		last := map[string]*run{}
		for _, a := range at {
			r := w.run(u, a)
			if r == nil {
				break
			}
			if f := funcs[a.section]; len(f) > 0 {
				r.funcs, funcs[a.section] = f[:1:1], f[1:]
			}
			last[a.section] = r
		}
		for s, f := range funcs {
			switch {
			case len(f) == 0:
			case last[s] != nil:
				last[s].funcs = append(last[s].funcs, f...)
			case !plain(s):
				w.reason("%s has its first startup code with this priority", src)
			default:
				fresh = append(fresh, u)
			}
		}
	}
	slices.SortStableFunc(fresh, func(a, b int) int {
		is, known := w.before(a, b)
		if a != b && !known {
			w.unordered(a)
		}
		if is {
			return -1
		}
		return 1
	})
	for i, u := range fresh {
		w.insert(u, fresh[:i])
	}
}

// plain reports whether a section has startup code without a priority.
func plain(section string) bool {
	return section == ".init_array" || section == "__mod_init_func" || section == "__init_offsets"
}

func (w *whole) unordered(u int) {
	w.reason("%s has its first startup code, and it isn't clear when it has to run", w.units[u].Source)
}

// run replaces one of the executable's startup functions, at first with
// nothing.
func (w *whole) run(u int, a anchor) *run {
	if a.at.Size != 0 && a.at.Size < w.JumpSize {
		w.reason("the startup code of %s is too small to redirect", w.units[u].Source)
		return nil
	}
	w.runs = append(w.runs, &run{at: a.at})
	return w.runs[len(w.runs)-1]
}

// insert finds the place for the startup code of a unit that had none: after
// that of the unit linked before it. done are the ones inserted already, in
// order.
func (w *whole) insert(u int, done []int) {
	mine := func(u int) (out []call) {
		for _, h := range w.is[u] {
			if plain(h.section) && h.unnamed() && h.atom != nil {
				out = append(out, w.call(u, h))
			}
		}
		return out
	}
	known := map[int]bool{} // by index: what the sources say about
	before, after := -1, -1 // units
	have := map[int][]anchor{}
	for v := range w.units {
		at, ok := w.anchors(v)
		if !ok {
			w.unordered(u)
			return
		}
		for _, a := range at {
			known[a.index] = true
			if plain(a.section) {
				have[v] = append(have[v], a)
			}
		}
		if len(have[v]) == 0 {
			continue
		}
		switch is, sure := w.before(v, u); {
		case !sure:
			w.unordered(u)
			return
		case is && (before < 0 || w.later(v, before)):
			before = v
		case !is && (after < 0 || w.later(after, v)):
			after = v
		}
	}
	alien := func(i int) bool { // assembly, or a library in the executable
		return i >= 0 && i < len(w.held.Startup) && !known[i] && !slices.Contains([]string{"frame_dummy", "init_have_lse_atomics"}, w.held.Startup[i].Name)
	}
	if before < 0 && after < 0 {
		m := w.main()
		for i := range w.held.Startup {
			if known[i] || alien(i) { // those with a priority run first, but that isn't sure
				m = nil
			}
		}
		if m == nil || m.state != inPlace {
			w.unordered(u)
			return
		}
		w.first = append(w.first, mine(u)...)
		return
	}
	v, next := after, -1
	if before >= 0 {
		v, next = before, 1
	}
	a := have[v][0]
	if next > 0 {
		a = have[v][len(have[v])-1]
	}
	if a.named || alien(a.index+next) {
		w.unordered(u)
		return
	}
	i := slices.IndexFunc(w.runs, func(r *run) bool { return r.at == a.at })
	if i < 0 {
		// Its code didn't change, but the old copy is replaced by a jump.
		if f := mine(v); len(have[v]) == len(f) && w.run(v, a) != nil {
			i = len(w.runs) - 1
			w.runs[i].funcs = f[:1]
			if next > 0 {
				w.runs[i].funcs = f[len(f)-1:]
			}
		} else {
			w.unordered(u)
			return
		}
	}
	r, funcs := w.runs[i], mine(u)
	if next > 0 {
		r.funcs = append(slices.Clip(r.funcs), funcs...)
		return
	}
	n := 0 // those before it are in front of what was there already
	for _, v := range done {
		n += len(mine(v))
	}
	r.funcs = slices.Insert(slices.Clip(r.funcs), n, funcs...)
}

func (w *whole) main() *item {
	for _, n := range []string{"main", "_main"} {
		if d, ok := w.defs[n]; ok {
			return w.items[d.sym.Atom]
		}
	}
	return nil
}

func (w *whole) later(a, b int) bool {
	is, _ := w.before(b, a)
	return is
}

// redirect lists the jumps from the executable to the new code.
func (w *whole) redirect() {
	for _, pl := range w.order {
		it := w.items[pl.atom]
		if pl.atom.Kind == obj.Text && (it != nil && it.entry || obj.IsStartup(pl.atom.Name())) {
			w.patch.Startup = append(w.patch.Startup, Redirect{At: pl.addr, Body: pl.addr, ToSize: pl.atom.Size, Name: pl.atom.Name(), Source: pl.source, Is: pl.file.Fingerprint(pl.atom)})
		}
		if it == nil || it.entry || it.a.Kind != obj.Text || it.state != inPlace {
			continue
		}
		to := pl.addr
		if len(w.first) > 0 && it == w.main() {
			to = w.sequence(append(slices.Clone(w.first), call{pl, 0}))
		}
		for _, k := range it.homes {
			w.patch.Redirects = append(w.patch.Redirects, Redirect{At: k.Addr, To: to, Size: k.Size, ToSize: pl.atom.Size, Name: pl.atom.Name(), Source: pl.source, Body: pl.addr, Is: pl.file.Fingerprint(pl.atom)})
		}
	}
	for _, r := range w.runs {
		w.patch.Redirects = append(w.patch.Redirects, Redirect{At: r.at.Addr, To: w.sequence(r.funcs), Size: r.at.Size})
	}
}

// sequence returns the address of code that calls functions one after the
// other, all with the arguments it gets, and returns what the last one does.
func (w *whole) sequence(funcs []call) uint64 {
	if len(funcs) == 1 {
		return funcs[0].pl.addr + funcs[0].off
	}
	w.patch.Code = pad(w.patch.Code, 16)
	at := w.patch.CodeAddr + uint64(len(w.patch.Code))
	var to []uint64
	for _, f := range funcs {
		to = append(to, f.pl.addr+f.off)
	}
	if w.JumpSize == 4 {
		w.patch.Code = append(w.patch.Code, sequenceARM64(to)...)
	} else {
		w.patch.Code = append(w.patch.Code, sequenceX86(to)...)
	}
	return at
}

func sequenceX86(to []uint64) []byte {
	if len(to) == 0 {
		return []byte{0xc3} // ret
	}
	b := []byte{0x57, 0x56, 0x52} // push rdi, rsi, rdx
	for _, f := range to[:len(to)-1] {
		b = append(b, 0x48, 0x8b, 0x7c, 0x24, 0x10, 0x48, 0x8b, 0x74, 0x24, 0x08, 0x48, 0x8b, 0x14, 0x24) // mov rdi, rsi, rdx from the stack
		b = le.AppendUint64(append(b, 0x48, 0xb8), f)                                                     // mov rax, f
		b = append(b, 0xff, 0xd0)                                                                         // call rax
	}
	b = append(b, 0x5a, 0x5e, 0x5f) // pop rdx, rsi, rdi
	b = le.AppendUint64(append(b, 0x48, 0xb8), to[len(to)-1])
	return append(b, 0xff, 0xe0) // jmp rax
}

func sequenceARM64(to []uint64) []byte {
	if len(to) == 0 {
		return le.AppendUint32(nil, 0xd65f03c0) // ret
	}
	in := []uint32{0xa9bd7bfd, 0x910003fd, 0xa90107e0, 0xf90013e2} // stp x29, x30, [sp, -48]!; mov x29, sp; stp x0, x1, [sp, 16]; str x2, [sp, 32]
	const words = 5
	n := len(in) + words*(len(to)-1) + words
	n += n % 2 // the addresses are aligned
	for i := range to {
		in = append(in, 0xa94107e0, 0xf94013e2) // ldp x0, x1, [sp, 16]; ldr x2, [sp, 32]
		if i == len(to)-1 {
			in = append(in, 0xa8c37bfd) // ldp x29, x30, [sp], 48
		}
		in = append(in, 0x58000010|uint32(n+2*i-len(in))<<5) // ldr x16, address
		if i < len(to)-1 {
			in = append(in, 0xd63f0200, 0xd503201f) // blr x16; nop
		} else {
			in = append(in, 0xd61f0200) // br x16
		}
	}
	for len(in) < n {
		in = append(in, 0xd503201f)
	}
	var b []byte
	for _, i := range in {
		b = le.AppendUint32(b, i)
	}
	for _, f := range to {
		b = le.AppendUint64(b, f)
	}
	return b
}
