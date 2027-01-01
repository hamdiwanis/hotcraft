package obj

import "slices"

// at returns where in its atom a reference from code to a symbol leads. The
// addend on x86 is relative to the end of the instruction, and a pointer to the
// symbol always is to its start.
func (r Reloc) at(s *Sym) int64 {
	switch r.Kind {
	case PCRel32, Call32:
		return int64(s.Off) + r.Add + 4 + int64(r.Tail)
	case GOTPCRel32:
		return int64(s.Off)
	}
	return int64(s.Off) + r.Add
}

// At returns where in its atom a reference to a symbol leads. In data, an
// offset may count from the start of a table.
func (f *File) At(from *Atom, r Reloc, s *Sym) int64 {
	if from.Kind == Text {
		return r.at(s)
	}
	at := int64(s.Off) + r.Add
	switch r.Kind {
	case Diff32, Diff64:
		if r.Sub.Atom != from {
			return at
		}
		at += int64(r.Off) - int64(r.Sub.Off)
	case PCRel32, PCRel64, Call32, Offset32:
	default:
		return r.at(s)
	}
	if slices.ContainsFunc(from.Names, func(n *Sym) bool { return IsVTable(n.Name) }) {
		return 0
	}
	if in := at - int64(r.Off) + f.base(from, int64(r.Off)); at != 0 && in >= 0 { // else from the entry itself
		return in
	}
	return at
}

// base returns where the table around a place in data begins, as far as the
// file refers to it.
func (f *File) base(a *Atom, off int64) int64 {
	if f.bases == nil {
		f.bases = map[*Atom][]int64{}
		for _, b := range f.Atoms {
			for _, r := range b.Relocs {
				if t := r.Sym.Atom; t != nil && t.Kind != Text && b.Kind == Text {
					f.bases[t] = append(f.bases[t], f.At(b, r, r.Sym))
				}
			}
		}
		for _, s := range f.Defs {
			if t := s.Atom; t != nil && t.Kind != Text {
				f.bases[t] = append(f.bases[t], int64(s.Off))
			}
		}
	}
	base := int64(0)
	for _, b := range f.bases[a] {
		if b <= off {
			base = max(base, b)
		}
	}
	return base
}

// Behind lists the references in the part of an atom that one from a function leads to.
func (f *File) Behind(a *Atom, r Reloc) []Reloc {
	t := r.Sym.Atom
	if t == nil || t.Kind == Text {
		return nil
	}
	from := f.base(t, f.At(a, r, r.Sym))
	return slices.DeleteFunc(slices.Clone(t.Relocs), func(r Reloc) bool { return f.base(t, int64(r.Off)) != from })
}

// direct reports whether a function calls or jumps to what r names, and
// doesn't take its address.
func (a *Atom) direct(r Reloc) bool {
	switch r.Kind {
	case Call32, Call26:
		return true
	case PCRel32:
		if r.Off < 1 || r.Off > uint64(len(a.Data)) {
			return false
		}
		op := a.Data[r.Off-1]
		return op == 0xe8 || op == 0xe9 || op&0xf0 == 0x80 && r.Off > 1 && a.Data[r.Off-2] == 0x0f
	}
	return false
}

// Calls returns the functions of its own file that a function calls directly.
func Calls(a *Atom) []*Atom {
	var out []*Atom
	for _, r := range a.Relocs {
		t := r.Sym.Atom
		switch {
		case t == nil || t.Kind != Text:
		case IsPart(t.Name()):
			if !IsPart(a.Name()) {
				out = append(out, Calls(t)...)
			}
		case a.direct(r) && r.at(r.Sym) == 0:
			out = append(out, t)
		}
	}
	return out
}

// Outside reports whether a function calls one of another file, or what a
// pointer leads to.
func (f *File) Outside(a *Atom) bool {
	return f.Leads(a) || slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return r.Sym.Atom == nil && a.direct(r) })
}

// Pointed returns the functions whose address the file uses for something
// else than calling them.
func (f *File) Pointed() map[string]bool {
	out := map[string]bool{}
	for _, a := range f.Atoms {
		if a.Kind == Init {
			continue
		}
		for _, r := range a.Relocs {
			t := r.Sym.Atom
			if t == nil || t.Kind != Text || a.Kind == Text && a.direct(r) || a.Kind == ROData && r.Kind == PCRel32 {
				continue // a jump table is relative to itself
			}
			if f.At(a, r, r.Sym) == 0 {
				for _, n := range t.Names {
					out[n.Name] = true
				}
			}
		}
	}
	return out
}

// Cases returns the places in a function that its jump tables lead to.
func (f *File) Cases(a *Atom) []int64 {
	if f.arm64 {
		if out := a.casesARM(); out != nil {
			return out
		}
	}
	tables := map[*Atom][]int64{}
	for _, r := range a.Relocs {
		if t := r.Sym.Atom; t != nil && t.Kind == ROData {
			tables[t] = append(tables[t], constant(r, r.Sym))
		}
	}
	var out []int64
	for t, starts := range tables {
		for _, r := range t.Relocs {
			if r.Sym.Atom != a {
				continue
			}
			to := int64(r.Sym.Off) + r.Add
			if r.Kind == PCRel32 { // from the start of the table
				start := int64(0)
				for _, s := range starts {
					if s <= int64(r.Off) {
						start = max(start, s)
					}
				}
				to -= int64(r.Off) - start
			}
			out = append(out, to)
		}
	}
	return out
}
