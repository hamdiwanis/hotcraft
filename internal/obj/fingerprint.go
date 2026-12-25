package obj

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"regexp"
	"slices"
)

// Fingerprint identifies what an atom does. Two atoms with equal
// fingerprints behave the same, whatever the numbering of the compiler's
// private labels: a reference to a string or an unnamed constant counts by
// content, one to a function or a variable by name. A named constant counts
// by both, so changing a const table changes the functions that read it.
//
// The types without a name that it mentions follow after a space each: their
// numbers aren't part of what it does, but which ones they are is.
func (f *File) Fingerprint(a *Atom) string {
	if f.fps == nil {
		f.fps = map[*Atom]string{}
	}
	if s, ok := f.fps[a]; ok {
		return s
	}
	f.fps[a] = "cycle:" + a.Name() // while it is being computed
	h := &text{Writer: sha256.New()}
	switch a.Kind {
	case Data, BSS, TLS:
		// A Mach-O variable reaches to the next one, padding included, and so
		// depends on its neighbours. A new size is a new type: layout sees it.
		fmt.Fprintf(h, "%d ", a.Kind)
		h.Write(bytes.TrimRight(a.Data, "\x00"))
	default:
		fmt.Fprintf(h, "%d %d ", a.Kind, a.Size)
		h.Write(a.Data)
	}
	for _, r := range a.Relocs {
		fmt.Fprintf(h, "\n%d %d ", r.Off, r.Kind)
		f.target(h, a, r, r.Sym)
		if r.Sub != nil {
			io.WriteString(h, " - ")
			f.target(h, a, Reloc{Kind: r.Kind}, r.Sub)
		}
	}
	if a.Kind == Text {
		for _, fr := range f.Frames[a] {
			f.handlers(h, fr)
		}
	}
	s := h.sum()
	f.fps[a] = s
	return s
}

// handlers adds which exceptions a function catches. Its code only has numbers
// for their types.
func (f *File) handlers(w *text, fr *Frame) {
	for _, r := range fr.FDE.Relocs {
		t := r.Sym.Atom
		if r.Off == 8 || t == nil { // where the function is
			continue
		}
		from := int64(r.Sym.Off) + r.Add
		end := int64(len(t.Data))
		for _, other := range f.tables(t) {
			if other > from {
				end = min(end, other)
			}
		}
		if from < 0 || from > end {
			continue
		}
		// Its data also says which calls may throw. After a change to a function
		// that code called at startup, that alone makes no difference.
		ran := IsStartup(fr.Func.Name())
		fmt.Fprint(w, "\nhandlers ")
		if !ran {
			w.Write(bytes.TrimRight(t.Data[from:end], "\x00"))
		}
		for _, r := range t.Relocs {
			if int64(r.Off) < from || int64(r.Off) >= end {
				continue
			}
			s := r.Sym
			if s.Atom != nil && s.Atom.Name() == "" { // a pointer to the type, one of many in a section
				for _, p := range s.Atom.Relocs {
					if int64(p.Off) == int64(s.Off)+r.Add {
						s, r.Add = p.Sym, p.Add
						break
					}
				}
			}
			if fmt.Fprintln(w); !ran {
				fmt.Fprint(w, int64(r.Off)-from, " ")
			}
			f.target(w, t, r, s)
		}
	}
}

// tables returns where exception tables begin in a section.
func (f *File) tables(t *Atom) []int64 {
	if f.excepts == nil {
		f.excepts = map[*Atom][]int64{}
		for _, fs := range f.Frames {
			for _, fr := range fs {
				for _, r := range fr.FDE.Relocs {
					if r.Off != 8 && r.Sym.Atom != nil {
						f.excepts[r.Sym.Atom] = append(f.excepts[r.Sym.Atom], int64(r.Sym.Off)+r.Add)
					}
				}
			}
		}
	}
	return f.excepts[t]
}

func (f *File) target(w *text, from *Atom, r Reloc, s *Sym) {
	t := s.Atom
	if t == nil {
		fmt.Fprintf(w, "extern %s %d", f.neutral(w, s.Name), r.Add)
		return
	}
	off := int64(s.Off) + r.Add
	name := t.Name()
	switch {
	case t == from:
		fmt.Fprintf(w, "self %d", off)
	case IsPart(name):
		fmt.Fprintf(w, "part %d %s", off, w.part(f.Fingerprint(t)))
	case IsStartup(name):
		// Their names are numbered, and any new string shifts the numbers.
		fmt.Fprintf(w, "startup %d %s", off, w.part(f.Fingerprint(t)))
	case name != "" && (t.Kind != ROData || IsVTable(name) || IsTypeInfo(name)):
		fmt.Fprintf(w, "name %s %d", f.neutral(w, name), off)
	case name != "":
		fmt.Fprintf(w, "const %s %d %s", f.neutral(w, name), off, w.part(f.Fingerprint(t)))
	case t.Kind == ROData && len(t.Relocs) == 0 && len(t.Data) > 0 && t.shared():
		// ELF keeps all strings of a file in one section. Hash what the
		// reference points at.
		w.Write(f.piece(t, constant(r, s)))
	default:
		fmt.Fprintf(w, "private %d %s", off, w.part(f.Fingerprint(t)))
	}
}

// shared reports whether the atom is a whole section holding many constants.
// gcc may put a function's name in the section's, but other functions use the
// constants in it too.
func (a *Atom) shared() bool {
	return a.Section == ".rodata" || constants.MatchString(a.Section)
}

var constants = regexp.MustCompile(`^\.rodata\.(.+\.)?(str\d+\.|cst)\d+$`)

// piece returns the constant at off: up to its NUL if it's a string, and up to
// the next constant that something refers to. Zeros at the end may be padding,
// which depends on what follows, so they don't count.
func (f *File) piece(a *Atom, off int64) []byte {
	if off < 0 || off >= int64(len(a.Data)) {
		return []byte(fmt.Sprint("outside ", off))
	}
	if f.starts == nil {
		f.starts = map[*Atom][]int64{}
		for _, b := range f.Atoms {
			for _, r := range b.Relocs {
				if t := r.Sym.Atom; t != nil && t.shared() {
					f.starts[t] = append(f.starts[t], constant(r, r.Sym))
				}
			}
		}
		for _, s := range f.starts {
			slices.Sort(s)
		}
	}
	s := f.starts[a]
	next := int64(len(a.Data))
	if i, _ := slices.BinarySearch(s, off+1); i < len(s) {
		next = min(next, s[i])
	}
	end := int64(bytes.IndexByte(a.Data[off:], 0)) + 1 + off
	if end <= off {
		end = next
	}
	b := a.Data[off:max(end, next)]
	return bytes.TrimRight(b, "\x00")
}

// constant returns where in its section a reference points. An x86 addend is
// relative to the end of the instruction, at least 4 bytes on.
func constant(r Reloc, s *Sym) int64 {
	at := int64(s.Off) + r.Add
	if r.Kind == PCRel32 {
		at += 4 + int64(r.Tail)
	}
	return at
}
