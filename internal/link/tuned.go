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
	Name    string
	At      []uint64 // and the program's own copy of it
	Was, Is []byte
}

const maxValue = 1 << 10

// tune notes the new initial value of a variable if nothing could have set it.
func (l *linker) tune(source string, f *obj.File, a *obj.Atom, k *Known) {
	old := l.Objects[source]
	if old == nil || l.carry || k.TLS || k.Shared || a.Size == 0 || a.Size > maxValue || a.Kind == obj.TLS {
		return
	}
	d := old.Defs[a.Name()]
	if d == nil || d.Atom == nil || d.Off != 0 || d.Atom.Size != a.Size || d.Atom.Kind != obj.Data && d.Atom.Kind != obj.BSS || len(d.Atom.Relocs)+len(a.Relocs) > 0 {
		return
	}
	if !l.onlyReads(source, old, d.Atom) || !l.onlyReads(source, f, a) {
		return
	}
	if a.Names[0].Global {
		for _, m := range append([]*linker{l}, l.peers...) {
			for src, o := range m.objects {
				if (m != l || src != source) && !m.onlyReads(src, o, a) {
					return
				}
			}
			for _, c := range m.changes {
				if o := m.Objects[c.Source]; o != nil && (m != l || c.Source != source) && !m.onlyReads(c.Source, o, a) {
					return
				}
			}
		}
	}
	at, ok := l.instances(k, a.Name())
	if !ok {
		return
	}
	value := func(a *obj.Atom) []byte {
		return append(slices.Clone(a.Data), make([]byte, a.Size-uint64(len(a.Data)))...)
	}
	l.patch.Values = append(l.patch.Values, Value{a.Name(), at, value(d.Atom), value(a)})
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
