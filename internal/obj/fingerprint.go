package obj

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"slices"
	"strings"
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
	switch {
	case a.Kind == Data, a.Kind == BSS, a.Kind == TLS, a.Section == ".xdata":
		// A Mach-O variable reaches to the next one, padding included, and so
		// depends on its neighbours. A new size is a new type: layout sees it.
		fmt.Fprintf(h, "%d ", a.Kind)
		h.Write(bytes.TrimRight(a.Data, "\x00"))
	case a.Kind == ROData:
		if name, _, ok := bytes.Cut(a.Data, []byte{0}); ok && strings.HasPrefix(strings.TrimLeft(a.Name(), "_"), "ZTS") {
			fmt.Fprintf(h, "%d %s", a.Kind, name) // Mach-O doesn't tell it from constants without a name after it
			break
		}
		fallthrough
	default:
		b := f.unrooted(a.Data)
		fmt.Fprintf(h, "%d %d ", a.Kind, a.Size-uint64(len(a.Data)-len(b)))
		h.Write(a.Lead)
		h.Write(b)
	}
	for _, r := range a.Relocs {
		fmt.Fprintf(h, "\n%d %d ", r.Off, r.Kind)
		if r.Kind == Unknown {
			fmt.Fprintf(h, "%d ", r.Type)
		}
		f.target(h, a, r, r.Sym)
		if r.Sub != nil {
			io.WriteString(h, " - ")
			f.target(h, a, Reloc{Kind: r.Kind}, r.Sub)
		}
	}
	if a.Kind == Text && f.COFF {
		f.described(h, a)
	} else if a.Kind == Text {
		f.handlers(h, a)
	}
	if a.NoUnwind { // what it catches is unknown, too
		for _, t := range f.Atoms {
			if t.Section == "__gcc_except_tab" {
				io.WriteString(h, f.Fingerprint(t))
			}
		}
	}
	s := h.sum()
	f.fps[a] = s
	return s
}

func (f *File) unrooted(b []byte) []byte {
	if f.Copy[0] != "" {
		b = bytes.ReplaceAll(b, []byte(f.Copy[0]), []byte(f.Copy[1]))
	}
	if f.Root == "" {
		return b
	}
	return bytes.ReplaceAll(b, []byte(f.Root), nil)
}

func (f *File) target(w *text, from *Atom, r Reloc, s *Sym) {
	t := s.Atom
	if t == nil {
		fmt.Fprintf(w, "extern %s %d", f.neutral(w, s.Name), r.Add)
		return
	}
	off := int64(s.Off) + r.Add
	name := t.Name()
	b, start := t.merged(r, s)
	if b == nil {
		b, start = f.guards(from, t, constant(r, s))
	}
	switch {
	case t == from:
		fmt.Fprintf(w, "self %d", off)
	case s.Thunk(): // its place depends on the function before it
		fmt.Fprintf(w, "name %s %d", f.neutral(w, s.Name), r.Add)
	case IsPart(name):
		fmt.Fprintf(w, "part %d %s", off, w.part(f.Fingerprint(t)))
	case IsStartup(name):
		// Their names are numbered, and any new string shifts the numbers.
		fmt.Fprintf(w, "startup %d %s", off, w.part(f.Fingerprint(t)))
	case name != "" && (t.Kind != ROData || IsVTable(name) || IsTypeInfo(name)):
		// Which of a constructor's names comes first depends on the other functions.
		least := slices.MinFunc(t.Names, func(a, b *Sym) int { return strings.Compare(a.Name, b.Name) })
		fmt.Fprintf(w, "name %s %d", f.neutral(w, least.Name), off)
	case name != "":
		fmt.Fprintf(w, "const %s %d %s", f.neutral(w, name), off, w.part(f.Fingerprint(t)))
	case b != nil && !r.Unread:
		fmt.Fprintf(w, "constant %d ", constant(r, s)-start)
		w.Write(f.unrooted(b))
	default:
		fmt.Fprintf(w, "private %d %s", off, w.part(f.Fingerprint(t)))
	}
}

// merged returns the constant that a reference is to, and where it starts, if the
// linker merges the section's constants: it moves each by itself, so no code can
// reach another one from there. In other sections, nothing says where one ends.
func (a *Atom) merged(r Reloc, s *Sym) ([]byte, int64) {
	at := int64(s.Off)
	if s.Start {
		at += r.Add
	}
	if a.Kind != ROData || a.EntSize == 0 || len(a.Relocs) > 0 || at < 0 || at >= int64(len(a.Data)) {
		return nil, 0
	}
	return Merged(a.Data[at:], at, int64(a.EntSize), a.Strings), at
}

// guards is merged for the texts that gcc's address sanitizer keeps apart. It
// lists where they are. Optimised code may count from a place before a text, and
// that can be in another one.
func (f *File) guards(from, t *Atom, at int64) ([]byte, int64) {
	const apart, entry = 32, 64
	if f.guarded == nil {
		f.guarded = map[*Atom]map[int64]int64{}
		for _, a := range f.Atoms {
			if !strings.Contains(a.Section, ".LASAN0") {
				continue
			}
			for _, r := range a.Relocs {
				to := r.Sym.Atom
				if r.Off%entry != 0 || r.Off+entry > uint64(len(a.Data)) || r.Kind != Abs64 || to == nil || len(to.Relocs) > 0 {
					continue
				}
				if f.guarded[to] == nil {
					f.guarded[to] = map[int64]int64{}
				}
				begin := int64(r.Sym.Off) + r.Add
				f.guarded[to][begin] = begin + int64(le.Uint64(a.Data[r.Off+16:])) // with the space behind it
			}
		}
	}
	if f.optimised || from.Fitted || t.Kind != ROData || t.Name() != "" || at < 0 {
		return nil, 0
	}
	for begin := at - at%apart; begin >= 0; begin -= apart {
		if end, ok := f.guarded[t][begin]; ok && at < end && end <= int64(len(t.Data)) {
			return t.Data[begin:end], begin
		} else if ok {
			break
		}
	}
	return nil, 0
}

// Merged returns the constant that b starts with, or the rest of it. b is what a
// mergeable section has from a place on.
func Merged(b []byte, at, size int64, strings bool) []byte {
	if size <= 0 {
		return b
	}
	end := size - at%size
	for strings && end < int64(len(b)) && len(bytes.Trim(b[max(end-size, 0):end], "\x00")) > 0 {
		end += size
	}
	return b[:min(end, int64(len(b)))]
}

// handlers writes what a function catches. The code only has numbers for it.
func (f *File) handlers(w *text, a *Atom) {
	for _, fr := range f.Frames[a] {
		for _, r := range fr.FDE.Relocs {
			t := r.Sym.Atom
			if r.Off == 8 || t == nil || len(t.Data) == 0 {
				continue
			}
			from := int64(r.Sym.Off) + r.Add
			end := int64(len(t.Data))
			if from < 0 || from > end {
				continue
			}
			for _, other := range f.tables(t) {
				if other > from {
					end = min(end, other)
				}
			}
			// The table also says which calls may throw. After a change to a function
			// that code called at startup, that alone makes no difference.
			ran := IsStartup(fr.Func.Name())
			fmt.Fprint(w, "\ncatches ")
			if !ran {
				fmt.Fprintf(w, "%x", bytes.TrimRight(t.Data[from:end], "\x00"))
			}
			for _, r := range t.Relocs {
				off := int64(r.Off)
				if off < from || off >= end {
					continue
				}
				if fmt.Fprintln(w); !ran {
					fmt.Fprint(w, off-from, " ")
				}
				io.WriteString(w, f.caught(w, r))
			}
		}
	}
}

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

// An exception table refers to a type mostly through a pointer.
func (f *File) caught(w *text, r Reloc) string {
	t, off := r.Sym.Atom, int64(r.Sym.Off)+r.Add
	if t == nil {
		return f.neutral(w, r.Sym.Name)
	}
	if !IsTypeInfo(t.Name()) {
		for _, p := range t.Relocs {
			if int64(p.Off) == off {
				return f.caught(w, p)
			}
		}
	}
	if t.Name() == "" {
		return fmt.Sprint(t.Section, " ", off)
	}
	return fmt.Sprint(f.neutral(w, t.Name()), " ", off)
}

// Target says where a pointer in a variable leads, to compare it with that in another version.
func (f *File) Target(a *Atom, r Reloc) string {
	h := &text{Writer: sha256.New()}
	f.target(h, a, r, r.Sym)
	return h.sum()
}

// Constant returns what a reference is to, up to its end, if that is a text or a constant that
// the linker merges with others.
func (f *File) Constant(r Reloc) []byte {
	if r.Sym.Atom == nil {
		return nil
	}
	b, start := r.Sym.Atom.merged(r, r.Sym)
	if a := r.Sym.Atom; a.CStrings {
		b, start = Merged(a.Data, 0, 1, true), 0
	}
	if at := constant(r, r.Sym) - start; at >= 0 && at < int64(len(b)) {
		return b[at:]
	}
	return nil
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
