package link

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// move notes what starts anew because the program carries its objects over to
// a new layout. It reports whether that is so.
func (l *linker) move() (carry bool) {
	for _, c := range l.changes {
		carry = carry || c.Carry
		for _, a := range c.Fresh {
			l.reset = with(l.reset, a, true)
			k := l.Program.find(c.Source, a)
			if k == nil || l.moved[k] != "" {
				continue
			}
			if old := l.Objects[c.Source]; old != nil && a.Kind != obj.ROData {
				l.abandon(c.Source, old, a.Name(), k)
				if d := old.Defs[a.Name()]; d != nil && d.Atom != nil {
					l.patch.Behind = append(l.patch.Behind, Moved{a.Name(), k.Addr, k.Addr + max(d.Atom.Size, 1)})
				}
			}
			if !l.own(k) && !obj.IsVTable(a.Name()) {
				l.reason("%s can't be moved: another part of the program has it", a.Name())
			}
			l.moved[k] = a.Name()
			l.load(c.New, c.Source, a)
		}
	}
	return carry
}

// abandon looks for the destructor that the program has registered for the
// old copy of a variable. It would run the new code on the old layout.
func (l *linker) abandon(source string, old *obj.File, name string, k *Known) {
	d := old.Defs[name]
	if d == nil || d.Atom == nil {
		l.reason("%s has no old version to compare with", name)
		return
	}
	for _, a := range old.Atoms {
		if a.Kind != obj.Text {
			continue
		}
		var args []*obj.Sym
		for _, r := range a.Relocs {
			// gcc and clang make such a function for an array.
			if n := function(old, a, r.Off); r.Sym.Atom == d.Atom && (strings.HasPrefix(n, "tcf_") || strings.HasPrefix(n, "cxx_global_array_dtor")) {
				l.reason("the objects in %s are destroyed at exit, which can't be changed", name)
				return
			}
			atexit := strings.TrimLeft(r.Sym.Name, "_") == "cxa_atexit"
			if l.JumpSize == 4 {
				if !atexit {
					continue
				}
				destructor, object := arguments(old, a, r.Off)
				if r.Kind != obj.Call26 || destructor == nil || object == nil {
					l.reason("hcc can't tell whether the program destroys %s at exit", name)
					return
				}
				if object.Atom == d.Atom {
					l.spare(source, name, []*obj.Sym{destructor}, [2]uint64{k.Addr, d.Atom.Size})
				}
				continue
			}
			if !atexit && r.Kind != obj.Call32 && r.Kind != obj.Call26 {
				args = append(args, r.Sym)
				continue
			}
			if atexit && slices.ContainsFunc(args, func(s *obj.Sym) bool { return s.Atom == d.Atom }) {
				l.spare(source, name, args, [2]uint64{k.Addr, d.Atom.Size})
			}
			args = nil
		}
	}
}

// function returns the name of the function at an offset in an atom, without
// underscores: clang puts all code that runs at startup into one section.
func function(f *obj.File, a *obj.Atom, off uint64) string {
	var in *obj.Sym
	for _, d := range f.Defs {
		if d.Atom == a && d.Off <= off && (in == nil || d.Off > in.Off) {
			in = d
		}
	}
	if in == nil {
		return ""
	}
	return strings.TrimLeft(in.Name, "_")
}

// spare has the destructor among a call's arguments leave an object alone.
func (l *linker) spare(source, name string, args []*obj.Sym, object [2]uint64) {
	for _, s := range args {
		k := l.Globals[s.Name]
		if s.Atom != nil {
			k = l.Program.find(source, s.Atom)
			if s.Atom.Kind != obj.Text {
				continue
			}
		} else if strings.TrimLeft(s.Name, "_") == "dso_handle" {
			continue
		}
		in := l
		if k != nil && !l.own(k) {
			if !l.Lasting { // later, another object may be at the same address
				l.reason("%s would be destroyed by code of another library", name)
				return
			}
			in, k = l.theirs(k, s.Name)
		}
		if k == nil {
			l.reason("the program has no copy of the destructor of %s that can be replaced", name)
			return
		}
		in.leave[k.Addr] = append(in.leave[k.Addr], object)
	}
}

type reference struct {
	to   string
	call bool
}

type user struct {
	file   *obj.File
	source string
	atom   *obj.Atom
}

// users returns the functions that need a new version although their code may
// be the same: they use something that moves, or destroy what stays behind.
// Constants that point to one that moves have to move too, and so does what the program only
// reads.
func (l *linker) users(saved map[string]bool) (out []user) {
	if len(l.moved)+len(l.leave) == 0 {
		return nil
	}
	var sources []string
	for s := range l.objects {
		sources = append(sources, s)
	}
	slices.Sort(sources)
	// among lists what moves among the things that references of an atom are to, also
	// through constants without a name.
	var among func(source string, a *obj.Atom, refs []obj.Reloc, depth int) []reference
	among = func(source string, a *obj.Atom, refs []obj.Reloc, depth int) (out []reference) {
		for _, r := range refs {
			if n := l.moved[l.present(source, r.Sym)] + l.moved[l.present(source, r.Sub)]; n != "" {
				out = append(out, reference{n, r.Kind == obj.Call32 || r.Kind == obj.Call26})
			} else if t := r.Sym.Atom; t != nil && t != a && (t.Kind == obj.ROData && t.Name() == "" || t.Kind == obj.Text && obj.IsPart(t.Name())) && depth < 8 {
				to := t.Relocs
				if a.Kind == obj.Text && t.Kind == obj.ROData {
					to = l.objects[source].Behind(a, r)
				}
				out = append(out, among(source, t, to, depth+1)...)
			}
		}
		return out
	}
	refers := func(source string, a *obj.Atom) []reference { return among(source, a, a.Relocs, 0) }
	recast := func(r reference) bool { return slices.Contains(l.patch.recast, r.to) }
	for n := 0; n != len(l.patch.Moved); {
		n = len(l.patch.Moved)
		for _, source := range sources {
			f := l.objects[source]
			for _, a := range f.Atoms {
				if a.Kind != obj.ROData && a.Kind != obj.Data || obj.IsVTable(a.Name()) {
					continue
				}
				if k := l.was(source, a); k != nil && l.moved[k] == "" {
					if to := refers(source, a); len(to) == 0 || slices.ContainsFunc(to, recast) {
						continue
					} else if a.Kind == obj.ROData {
						l.moveConst(f, source, a, k)
					} else if l.rehouse(source, f, a, k) {
						l.patch.Kept = slices.DeleteFunc(l.patch.Kept, func(n string) bool { return n == a.Name() })
					}
				}
			}
		}
	}
	for _, source := range sources {
		f := l.objects[source]
		for _, a := range f.Atoms {
			if a.Kind == obj.Init || a.Kind == obj.Text && (obj.IsStartup(a.Name()) || obj.IsPart(a.Name())) {
				continue
			}
			k := l.was(source, a)
			unknown := k == nil && a.Name() != "" && !l.absent[source][a.Name()]
			if l.moved[k] != "" || unknown {
				continue
			}
			if a.Kind == obj.ROData && a.Name() == "" {
				continue
			}
			what := ""
			for _, r := range refers(source, a) {
				what = r.to
				if a.Kind != obj.Text || !recast(r) {
					continue
				}
				if !r.call {
					l.reason("the parameters or the result of %s changed, and %s takes its address", what, a.Name())
				} else if !saved[source] {
					l.reason("the parameters or the result of %s changed, and %s in %s still calls it the old way", what, a.Name(), filepath.Base(source))
				}
			}
			switch {
			case a.Kind == obj.Text && k == nil:
				if what != "" && l.Partial[source] {
					l.reason("the program has no copy of %s that can be replaced", a.Name())
				}
			case a.Kind == obj.Text && (what != "" || l.leave[k.Addr] != nil):
				out = append(out, user{f, source, a})
			case a.Kind != obj.Text && what != "":
				if slices.Contains(l.patch.recast, what) {
					l.reason("the parameters or the result of %s changed, and %s points to it", what, a.Name())
				} else {
					by := a.Name()
					if by == "" && strings.Contains(strings.ToLower(a.Section), "asan") {
						by = "AddressSanitizer"
					}
					l.reason("%s holds the address of %s, which moves", by, what)
				}
			}
		}
	}
	return out
}

// checkSize refuses a variable whose memory doesn't fit any more, but isn't
// known to be of a type that is carried over.
func (l *linker) checkSize(source string, a *obj.Atom) {
	if f := l.Objects[source]; f != nil && a.Kind != obj.ROData {
		if d := f.Defs[a.Name()]; d != nil && d.Atom != nil && d.Atom.Size != a.Size {
			l.reason("the size of %s changed", a.Name())
		}
	}
}

// guard returns the address of code that goes on at to, unless it is called
// for an object that was left behind.
func (l *linker) guard(k *Known, to uint64) uint64 {
	objects := append(slices.Clone(l.left[k.Addr]), l.leave[k.Addr]...)
	if len(objects) == 0 {
		return to
	}
	if l.leave[k.Addr] != nil {
		l.patch.commit = append(l.patch.commit, func() {
			if l.left == nil {
				l.left = map[uint64][][2]uint64{}
			}
			l.left[k.Addr] = objects
		})
	}
	l.patch.Code = padCode(l.patch.Code, 16)
	at := l.patch.CodeAddr + uint64(len(l.patch.Code))
	b := &l.patch.Code
	for _, o := range objects {
		if l.JumpSize == 4 {
			w := func(in uint32) { *b = le.AppendUint32(*b, in) }
			w(0xd2800010 | uint32(o[0]&0xffff)<<5)     // movz x16, #a
			w(0xf2a00010 | uint32(o[0]>>16&0xffff)<<5) // movk x16, #a, lsl #16
			w(0xf2c00010 | uint32(o[0]>>32&0xffff)<<5) // movk x16, #a, lsl #32
			w(0xd2800011 | uint32(o[1]&0xffff)<<5)     // movz x17, #n
			w(0xf2a00011 | uint32(o[1]>>16&0xffff)<<5) // movk x17, #n, lsl #16
			w(0xcb100010)                              // sub x16, x0, x16
			w(0xeb11021f)                              // cmp x16, x17
			w(0x54000042)                              // b.hs +8
			w(0xd65f03c0)                              // ret
			continue
		}
		*b = le.AppendUint64(append(*b, 0x49, 0xbb), o[0])         // movabs r11, a
		*b = append(*b, 0x48, 0x89, 0xf8, 0x4c, 0x29, 0xd8)        // mov rax, rdi; sub rax, r11
		*b = le.AppendUint32(append(*b, 0x48, 0x3d), uint32(o[1])) // cmp rax, n
		*b = append(*b, 0x73, 0x01, 0xc3)                          // jae +1; ret
	}
	here := l.patch.CodeAddr + uint64(len(*b))
	if l.JumpSize == 4 {
		*b = le.AppendUint32(*b, 0x14000000|uint32(int64(to-here)>>2)&0x03ffffff)
	} else {
		*b = le.AppendUint32(append(*b, 0xe9), uint32(to-here-5))
	}
	return at
}

// Moved is where the program has the old copy of a constant or variable.
type Moved struct {
	Name     string
	From, To uint64
}

// moveConst loads a new copy of a constant. Code that is running goes on with
// the old one.
func (l *linker) moveConst(f *obj.File, source string, a *obj.Atom, k *Known) {
	if !l.own(k) {
		l.reason("%s can't be moved: another part of the program has it", a.Name())
	}
	l.moved[k] = a.Name()
	pl, size := l.load(f, source, a), max(k.Size, 1)
	if old := l.Objects[source]; old != nil && old.Defs[a.Name()] != nil && old.Defs[a.Name()].Atom != nil {
		n := old.Defs[a.Name()].Atom.Size
		if size = max(size, n); l.Sizeless && k.since == 0 {
			size = max(n, 1) // the program's symbols reach to the next one, over constants without a name
		}
	}
	pl.least = max(pl.least, size)
	l.patch.Moved = append(l.patch.Moved, Moved{a.Name(), k.Addr, k.Addr + size})
}

// Variable names what the program has at an address.
func (p *Program) Variable(at uint64) (string, bool) {
	for _, t := range append(slices.Collect(maps.Values(p.Locals)), p.Globals) {
		for n, k := range t {
			if at == k.Addr || at > k.Addr && at < k.Addr+k.Size {
				return n, true
			}
		}
	}
	return "", false
}
