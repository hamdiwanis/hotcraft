package obj

import (
	"maps"
	"slices"
)

type copier struct {
	name  func(string) string
	atoms map[*Atom]*Atom
	syms  map[*Sym]*Sym
	todo  []*Atom
}

// copy returns the same file with other names for its symbols.
func (f *File) copy(name func(string) string) *File {
	c := &copier{name: name, atoms: map[*Atom]*Atom{}, syms: map[*Sym]*Sym{}}
	g := *f
	g.Atoms, g.Defs, g.Frames, g.memory, g.fps = make([]*Atom, len(f.Atoms)), map[string]*Sym{}, map[*Atom][]*Frame{}, map[string]*Sym{}, map[*Atom]string{}
	g.symbols, g.parts, g.excepts, g.guarded = maps.Clone(f.symbols), nil, nil, nil
	for i, a := range f.Atoms {
		g.Atoms[i] = c.atom(a)
	}
	for n, s := range f.Defs {
		g.Defs[name(n)] = c.sym(s)
	}
	for v, s := range f.memory {
		g.memory[v] = c.sym(s)
	}
	records := map[*Record]*Record{}
	record := func(r *Record) *Record {
		if r != nil && records[r] == nil {
			records[r] = &Record{Data: r.Data, Relocs: c.relocs(r.Relocs)}
		}
		return records[r]
	}
	for a, frames := range f.Frames {
		for _, fr := range frames {
			g.Frames[c.atom(a)] = append(g.Frames[c.atom(a)], &Frame{Func: c.atom(fr.Func), CIE: record(fr.CIE), FDE: record(fr.FDE)})
		}
	}
	for a, fp := range f.fps {
		g.fps[c.atom(a)] = fp
	}
	c.finish()
	if read := f.Sections; read != nil {
		g.Sections = func() ([]DebugSection, error) {
			out, err := read()
			for _, d := range out {
				for i, r := range d.Relocs {
					d.Relocs[i].Sym = c.sym(r.Sym)
				}
			}
			c.finish()
			return out, err
		}
	}
	return &g
}

func (c *copier) atom(a *Atom) *Atom {
	if a == nil || c.atoms[a] != nil {
		return c.atoms[a]
	}
	b := *a
	c.atoms[a] = &b
	c.todo = append(c.todo, &b)
	return &b
}

func (c *copier) sym(s *Sym) *Sym {
	if s == nil || c.syms[s] != nil {
		return c.syms[s]
	}
	t := *s
	c.syms[s] = &t
	t.Name, t.Atom = c.name(s.Name), c.atom(s.Atom)
	return &t
}

func (c *copier) relocs(list []Reloc) []Reloc {
	out := slices.Clone(list)
	for i, r := range out {
		out[i].Sym, out[i].Sub = c.sym(r.Sym), c.sym(r.Sub)
	}
	return out
}

// finish has the copied atoms refer to copies.
func (c *copier) finish() {
	for len(c.todo) > 0 {
		a := c.todo[len(c.todo)-1]
		c.todo = c.todo[:len(c.todo)-1]
		a.Names, a.Relocs = slices.Clone(a.Names), c.relocs(a.Relocs)
		for i, s := range a.Names {
			a.Names[i] = c.sym(s)
		}
		if at := a.at; at != nil {
			a.at = func(off uint64) (*Atom, uint64) {
				t, off := at(off)
				t = c.atom(t)
				c.finish()
				return t, off
			}
		}
	}
}
