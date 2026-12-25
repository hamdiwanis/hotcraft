package obj

// At returns where in its atom a reference to a symbol leads. The addend on x86
// is relative to the end of the instruction, and a pointer to the symbol always
// is to its start.
func (r Reloc) At(s *Sym) int64 {
	switch r.Kind {
	case PCRel32, Call32:
		return int64(s.Off) + r.Add + 4 + int64(r.Tail)
	case GOTPCRel32:
		return int64(s.Off)
	}
	return int64(s.Off) + r.Add
}

// start reports whether r stands for the first address of its symbol's atom.
func (r *Reloc) start() bool { return r.At(r.Sym) == 0 }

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
		case a.direct(r) && r.start():
			out = append(out, t)
		}
	}
	return out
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
			if r.start() {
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
