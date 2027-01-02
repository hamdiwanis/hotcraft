package link

import (
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/code"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Value is a new initial value that a running program can have, as all that hotcraft
// knows of it only reads the variable.
type Value struct {
	Name     string
	At       []uint64 // and the program's own copy of it
	Was, Is  []byte
	Pointers []Pointer // those in Was
	Stay     []uint64  // where Is gets the pointers that the program has there
}

// Pointer is one in a variable, and what it leads to: a constant text, or something that
// the program has.
type Pointer struct {
	Off  uint64
	Text []byte
	To   uint64
}

const maxValue = 1 << 16

func TypeChanged(name string) string { return "the type of " + name + " changed" }

// grow reports whether an array has another number of elements. It gives it a new place, and
// every function that uses it a new version, if nothing could have set it.
func (l *linker) grow(source string, f *obj.File, a *obj.Atom, k *Known) bool {
	i := slices.IndexFunc(l.changes, func(c Change) bool { return c.Source == source && slices.Contains(c.Longer, a.Name()) })
	if i < 0 {
		return false
	}
	if l.rehouse(source, f, a, k) {
		if l.grown == nil {
			l.grown = map[string]bool{}
		}
		l.grown[a.Name()] = true
	}
	return true
}

// rehouse gives a variable a new place, as if it were constant, if nothing could have set it.
func (l *linker) rehouse(source string, f *obj.File, a *obj.Atom, k *Known) bool {
	_, v, ok := l.unset(source, f, a, k)
	if !ok || len(v.At) > 1 || !l.own(k) || a.Kind != obj.Data && a.Kind != obj.BSS {
		return false
	}
	l.patch.Rehoused = append(l.patch.Rehoused, v)
	l.moveConst(f, source, a, k)
	return true
}

// tune notes the new initial value of a variable if nothing could have set it.
func (l *linker) tune(source string, f *obj.File, a *obj.Atom, k *Known) {
	if l.moved[k] != "" {
		return
	}
	d, v, ok := l.unset(source, f, a, k)
	if !ok || !l.Sizeless && d.Size != a.Size || slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return !isAddress(a, r) }) {
		return
	}
	old := l.Objects[source]
	n := min(uint64(len(v.Was)), a.Size)
	if !ends(d, n) || !ends(a, n) {
		return
	}
	v.Was, v.Is = v.Was[:n], contents(a)[:n]
	image := &obj.Atom{Kind: obj.Data, Data: v.Is, Size: n, Align: 8}
	texts := map[string]*obj.Atom{}
	for _, r := range a.Relocs {
		if slices.ContainsFunc(d.Relocs, func(o obj.Reloc) bool { return o.Off == r.Off && old.Target(d, o) == f.Target(a, r) }) {
			v.Stay = append(v.Stay, r.Off)
			continue
		}
		if b := f.Constant(r); b != nil {
			t := texts[string(b)]
			if t == nil {
				t = &obj.Atom{Kind: obj.ROData, Data: b, Size: uint64(len(b)), Align: max(r.Sym.Atom.Align, 1)}
				texts[string(b)] = t
			}
			r = obj.Reloc{Off: r.Off, Kind: r.Kind, Sym: &obj.Sym{Atom: t}}
		}
		image.Relocs = append(image.Relocs, r)
	}
	if len(image.Relocs) > 0 {
		l.images = append(l.images, valueImage{len(l.patch.Values), l.load(f, source, image)})
	}
	l.patch.Values = append(l.patch.Values, v)
}

func contents(a *obj.Atom) []byte {
	return append(slices.Clone(a.Data), make([]byte, a.Size-uint64(len(a.Data)))...)
}

// ends reports whether nothing comes after the first n bytes of a variable. Mach-O
// doesn't say how long one is, so what lies between it and the next one counts as its own.
func ends(a *obj.Atom, n uint64) bool {
	return !slices.ContainsFunc(contents(a)[n:], func(b byte) bool { return b != 0 }) && !slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Off+8 > n })
}

// unset returns what a variable was and its old initial value, if nothing that hcc has the
// source of sets it.
func (l *linker) unset(source string, f *obj.File, a *obj.Atom, k *Known) (*obj.Atom, Value, bool) {
	var v Value
	old := l.Objects[source]
	if old == nil || l.carry || k.TLS || k.Shared || a.Size == 0 || a.Size > maxValue || a.Kind == obj.TLS {
		return nil, v, false
	}
	d := old.Defs[a.Name()]
	if d == nil || d.Atom == nil || d.Off != 0 || d.Atom.Size > maxValue || d.Atom.Kind != obj.Data && d.Atom.Kind != obj.BSS {
		return nil, v, false
	}
	was, ok := l.leads(source, old, d.Atom)
	if !ok || !l.onlyReads(source, old, d.Atom) || !l.onlyReads(source, f, a) {
		return nil, v, false
	}
	if a.Names[0].Global {
		for _, m := range append([]*linker{l}, l.peers...) {
			for src, o := range m.objects {
				if (m != l || src != source) && !m.onlyReads(src, o, a) {
					return nil, v, false
				}
			}
			for _, c := range m.changes {
				if o := m.Objects[c.Source]; o != nil && (m != l || c.Source != source) && !m.onlyReads(c.Source, o, a) {
					return nil, v, false
				}
			}
		}
	}
	n := d.Atom.Size
	if l.Sizeless { // the program may have the next variable closer to it than the object file
		if n = min(n, k.Size); n == 0 || !ends(d.Atom, n) {
			return nil, v, false
		}
	}
	at, ok := l.instances(k, a.Name())
	return d.Atom, Value{Name: a.Name(), At: at, Was: contents(d.Atom)[:n], Pointers: was}, ok
}

// steady reports whether the program only reads a variable, and this save doesn't change it.
func (l *linker) steady(source, name string) bool {
	f := l.objects[source]
	if f == nil || f.Defs[name] == nil || f.Defs[name].Atom == nil {
		return false
	}
	a := f.Defs[name].Atom
	k := l.find(source, a)
	if k == nil || k.FP != f.Fingerprint(a) {
		return false
	}
	_, _, ok := l.unset(source, f, a, k)
	return ok
}

// valueImage is where a new initial value gets its pointers.
type valueImage struct {
	value int
	pl    *place
}

func (l *linker) readImages() {
	for _, i := range l.images {
		v := &l.patch.Values[i.value]
		v.Is = slices.Clone(l.bytes(i.pl.addr)[:len(v.Is)])
	}
}

// isAddress reports whether a reference is the address of something, which is right wherever it is.
func isAddress(a *obj.Atom, r obj.Reloc) bool {
	return r.Kind == obj.Abs64 && r.Sub == nil && r.Sym != nil && !r.ThreadLocal && r.Off+8 <= a.Size
}

// leads lists the pointers in a variable. It reports false if one isn't to a text or to
// something that the program has.
func (l *linker) leads(source string, f *obj.File, a *obj.Atom) (out []Pointer, ok bool) {
	for _, r := range a.Relocs {
		if !isAddress(a, r) {
			return nil, false
		}
		p := Pointer{Off: r.Off}
		if t := r.Sym.Atom; t != nil && t.Kind == obj.ROData && t.Name() == "" {
			if p.Text = f.Constant(r); p.Text == nil {
				return nil, false
			}
		} else if p.To, ok = l.there(source, r); !ok {
			return nil, false
		}
		out = append(out, p)
	}
	return out, true
}

// there returns the address of a function or a variable of the program that a pointer leads to.
func (l *linker) there(source string, r obj.Reloc) (uint64, bool) {
	s := r.Sym
	k := l.Globals[s.Name]
	if s.Atom != nil {
		k = l.was(source, s.Atom)
	}
	off := s.Off + uint64(r.Add)
	if k == nil || k.TLS || k.Picks || k.Kind == obj.Text && off != 0 {
		return 0, false
	}
	at, err := l.at(k, off)
	return at, err == nil
}

// instances returns where a variable is: a program can have its own copy of a library's.
func (l *linker) instances(k *Known, name string) ([]uint64, bool) {
	at, err := l.at(k, 0)
	if err != nil || at == k.Addr {
		return []uint64{at}, err == nil
	}
	copied := false
	for _, p := range l.peers {
		if o := p.Globals[name]; o != nil && o.FP != "" {
			return nil, false // another variable
		} else if o != nil {
			copied = copied || o.Addr == at
		}
	}
	return []uint64{k.Addr, at}, copied
}

// onlyReads reports whether a file is what the program runs, and only reads a variable.
func (l *linker) onlyReads(source string, f *obj.File, a *obj.Atom) bool {
	is := func(s *obj.Sym) bool {
		return s.Atom == a || (s.Atom == nil || s.Global) && slices.ContainsFunc(a.Names, func(n *obj.Sym) bool { return n.Global && n.Name == s.Name })
	}
	return l.Unsure[source] == nil && l.Foreign[source] == "" && !l.Optimised[source] && !l.Partial[source] && onlyReads(f, is)
}

// onlyReads reports whether nothing in a file could change a variable: its
// functions only read it, and nothing else has its address.
func onlyReads(f *obj.File, is func(*obj.Sym) bool) bool {
	arch := "amd64"
	if f.Arm64() {
		arch = "arm64"
	}
	gnu := len(f.Makers) > 0 && !slices.ContainsFunc(f.Makers, func(m string) bool { return !strings.HasPrefix(m, "GCC:") })
	for _, a := range f.Atoms {
		linked := func(from, to int) bool {
			return slices.ContainsFunc(a.Relocs, func(r obj.Reloc) bool { return r.Off >= uint64(from) && r.Off < uint64(to) })
		}
		results := 2
		if p := f.Places[a.Name()]; p.Number {
			results = 0
		} else if p.Single {
			results = 1
		}
		pads := func(at int) (out []int, err error) {
			all, err := f.Pads(a)
			for _, p := range all {
				if uint64(at) >= p.From && uint64(at) < p.To {
					out = append(out, int(p.At))
				}
			}
			return out, err
		}
		plain := func() (out []code.Local) {
			for _, p := range f.Pointers(a) {
				out = append(out, code.Local{Frame: p.Base == obj.FromFrame, Stack: p.Base == obj.FromStack, Off: p.Off})
			}
			return out
		}
		for _, r := range a.Relocs {
			if r.Sub != nil && is(r.Sub) {
				return false
			} else if r.Sym == nil || !is(r.Sym) {
				continue
			} else if a.Kind != obj.Text || a.Fitted {
				return false
			}
			switch r.Kind {
			case obj.Page21, obj.GOTPage21:
				continue
			case obj.PCRel32, obj.PageOff12, obj.GOTPCRel32, obj.GOTPageOff12:
			default:
				return false
			}
			if !code.OnlyReads(arch, a.Data, code.Use{At: int(r.Off), Pointer: r.Kind == obj.GOTPCRel32 || r.Kind == obj.GOTPageOff12, Results: results, Linked: linked, Pads: pads, Plain: plain, GNU: gnu}) {
				return false
			}
		}
	}
	return true
}
