package obj

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
)

// Fingerprint identifies what an atom does. Two atoms with equal
// fingerprints behave the same, whatever the numbering of the compiler's
// private labels: a reference to a string or an unnamed constant counts by
// content, one to a function or a variable by name. A named constant counts
// by both, so changing a const table changes the functions that read it.
func (f *File) Fingerprint(a *Atom) string {
	if f.fps == nil {
		f.fps = map[*Atom]string{}
	}
	if s, ok := f.fps[a]; ok {
		return s
	}
	f.fps[a] = "cycle:" + a.Name() // while it is being computed
	h := sha256.New()
	fmt.Fprintf(h, "%d %d ", a.Kind, a.Size)
	h.Write(a.Data)
	for _, r := range a.Relocs {
		fmt.Fprintf(h, "\n%d %d ", r.Off, r.Kind)
		f.target(h, a, r, r.Sym)
		if r.Sub != nil {
			io.WriteString(h, " - ")
			f.target(h, a, Reloc{Kind: r.Kind}, r.Sub)
		}
	}
	s := hex.EncodeToString(h.Sum(nil)[:16])
	f.fps[a] = s
	return s
}

func (f *File) target(w io.Writer, from *Atom, r Reloc, s *Sym) {
	t := s.Atom
	if t == nil {
		fmt.Fprintf(w, "extern %s %d", s.Name, r.Add)
		return
	}
	off := int64(s.Off) + r.Add
	name := t.Name()
	switch {
	case t == from:
		fmt.Fprintf(w, "self %d", off)
	case name != "" && (t.Kind != ROData || IsVTable(name) || IsTypeInfo(name)):
		fmt.Fprintf(w, "name %s %d", name, off)
	case name != "":
		fmt.Fprintf(w, "const %s %d %s", name, off, f.Fingerprint(t))
	case t.Kind == ROData && len(t.Relocs) == 0 && len(t.Data) > 0 && r.Kind != Abs64 && t.shared():
		// ELF keeps all strings of a file in one section. Hash what the
		// reference points at. An x86 addend is relative to the end of the
		// instruction, 4 bytes on.
		at := off
		if r.Kind == PCRel32 {
			at += 4
		}
		w.Write(t.piece(at))
	default:
		fmt.Fprintf(w, "private %d %s", off, f.Fingerprint(t))
	}
}

// shared reports whether the atom is a whole section holding many constants.
func (a *Atom) shared() bool {
	return a.Section == ".rodata" || bytes.HasPrefix([]byte(a.Section), []byte(".rodata.str")) ||
		bytes.HasPrefix([]byte(a.Section), []byte(".rodata.cst"))
}

// piece returns the constant at off: the string up to its NUL, and never
// less than 16 bytes, since it may be a number that starts with a zero byte.
// Taking a neighbour's bytes too can only make a function look changed.
func (a *Atom) piece(off int64) []byte {
	if off < 0 || off >= int64(len(a.Data)) {
		return []byte(fmt.Sprint("outside ", off))
	}
	b := a.Data[off:]
	n := bytes.IndexByte(b, 0) + 1
	if n == 0 {
		n = len(b)
	}
	least := 16
	if a.EntSize > 1 {
		least = int(a.EntSize)
	} else if bytes.HasPrefix([]byte(a.Section), []byte(".rodata.str")) {
		least = 0
	}
	return b[:min(len(b), max(n, least))]
}
