package obj

import (
	"cmp"
	"debug/dwarf"
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// Part is a part of a file's source, compiled before an edit and after it.
type Part struct {
	Was, Is *File
	Mark    string // functions that it only has the heads of refer to this
	Source  string // the file that was edited
}

// Has reports whether the part has a function with its body.
func (p *Part) Has(name string) bool {
	s := p.Was.Defs[cmp.Or(alias(name), name)]
	return s != nil && s.Atom != nil && !p.left(s.Atom)
}

func (p *Part) left(a *Atom) bool {
	return slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return strings.TrimLeft(r.Sym.Name, "_") == p.Mark })
}

// Graft returns the file as it would be after the edit: what differs between the
// two compiles of the part is put into it. If that isn't sure to give what a
// compile of all gives, why says what speaks against it. names are the functions
// with other code.
func (f *File) Graft(p Part) (_ *File, names []string, why string) {
	was, is := p.Was, p.Is
	if f.original != nil || was.optimised || is.optimised || f.optimised || f.arm64 != is.arm64 || f.MachO != is.MachO || f.Places == nil {
		return nil, nil, "it isn't what a compiler wrote"
	}
	for _, x := range []*File{f, was, is} {
		if slices.ContainsFunc(x.Atoms, func(a *Atom) bool { return a.Fitted }) {
			return nil, nil, "a function in it is optimised"
		}
	}
	if !slices.Equal(was.starts(), is.starts()) || !slices.Equal(was.Exits(), is.Exits()) || !slices.Equal(was.Elsewhere(), is.Elsewhere()) || was.ExecStack != is.ExecStack {
		return nil, nil, "the startup code differs"
	}
	if !reflect.DeepEqual(was.Rows, is.Rows) || !maps.Equal(was.Temps, is.Temps) || !slices.Equal(was.Made, is.Made) || !maps.Equal(was.Nested, is.Nested) {
		return nil, nil, "it has objects or functions without a name of their own"
	}
	g := &graft{File: f.copy(func(n string) string { return n }), Part: p, base: f, taken: map[*Atom]bool{}}
	g.fps, g.homes = nil, append(slices.Clone(f.homes), is)
	if why = g.compare(); why == "" {
		why = g.take()
	}
	if why == "" {
		why = g.drop()
	}
	if why != "" {
		return nil, nil, why
	}
	for i, a := range g.Atoms {
		a.Index = i
	}
	g.about()
	for a := range g.taken {
		if a.Kind == Text {
			names = append(names, a.Name())
		}
	}
	slices.Sort(names)
	return g.File, names, ""
}

// starts describes all code that runs at startup.
func (f *File) starts() []string {
	out := f.Startup()
	for _, a := range f.Atoms {
		if a.Kind == Init || IsStartup(a.Name()) {
			out = append(out, f.Fingerprint(a))
		}
	}
	slices.Sort(out)
	return out
}

type graft struct {
	*File
	Part
	base  *File
	taken map[*Atom]bool // of Is
	gone  []string       // names that only Was has
}

// compare finds what the edit changed, and whether the part has the same as the whole there.
func (g *graft) compare() string {
	for n, s := range g.Is.Defs {
		if s.Atom == nil || numberedByOrder(n) || alias(n) != "" {
			continue
		}
		old, whole := g.Was.Defs[n], g.base.Defs[n]
		fp := g.Is.Fingerprint(s.Atom)
		switch {
		case old == nil || old.Atom == nil:
			if s.Global && !s.Weak {
				return n + " is new"
			}
			if whole == nil || whole.Atom == nil {
				if g.left(s.Atom) {
					return n + " wasn't used before"
				}
				g.taken[s.Atom] = true
			} else if !g.left(s.Atom) && !alike(g.base, whole, g.Is, s) {
				return n + " differs"
			}
		case sameKind(old, s) && g.Was.Fingerprint(old.Atom) == fp:
		case g.left(s.Atom) || whole == nil || !alike(g.base, whole, g.Was, old):
			return n + " differs in the part"
		case !sameKind(whole, s):
			return n + " is something else now"
		default:
			g.taken[s.Atom] = true
		}
	}
	for n, s := range g.Was.Defs {
		if s.Atom == nil || numberedByOrder(n) || alias(n) != "" || g.Is.Defs[n] != nil {
			continue
		}
		if s.Global && !s.Weak {
			return n + " is gone"
		}
		g.gone = append(g.gone, n)
	}
	slices.Sort(g.gone)
	return ""
}

// alias returns the function that gcc gave another name for calls in the same file, or "".
func alias(name string) string {
	n, _, is := strings.Cut(name, ".localalias")
	if !is {
		return ""
	}
	return n
}

func sameKind(a, b *Sym) bool {
	return a.Atom.Kind == b.Atom.Kind && a.Global == b.Global && a.Weak == b.Weak && a.Unique == b.Unique && a.Picks == b.Picks && a.Hidden == b.Hidden && a.Shut == b.Shut &&
		a.Off == b.Off && a.Atom.Group == b.Atom.Group && a.Atom.EntSize == b.Atom.EntSize
}

// alike reports whether two compiles made the same of something, or differ only in what
// they know about exceptions.
func alike(a *File, s *Sym, b *File, t *Sym) bool {
	if s.Atom == nil || !sameKind(s, t) || !sameSize(a, s.Atom, t.Atom) {
		return false
	}
	x, y := a.Fingerprint(s.Atom), b.Fingerprint(t.Atom)
	_, others, _ := strings.Cut(x, " ")
	_, mine, _ := strings.Cut(y, " ") // types without a name
	return x == y || s.Atom.Kind == Text && mine == others && slices.Equal(a.uses(s.Atom), b.uses(t.Atom))
}

// Alike reports whether another compile made the same of a function.
func (f *File) Alike(name string, g *File) bool {
	name = cmp.Or(alias(name), name)
	a, b := f.Defs[name], g.Defs[name]
	return a != nil && b != nil && b.Atom != nil && alike(f, a, g, b)
}

func sameSize(f *File, a, b *Atom) bool { return f.MachO || a.Kind == Text || a.Size == b.Size }

// take copies what the edit changed.
func (g *graft) take() string {
	for n, s := range g.Is.Defs {
		if of := g.Defs[alias(n)]; s.Atom != nil && g.Defs[n] == nil && of != nil && of.Atom != nil && of.Off == s.Off {
			t := *s
			t.Atom = of.Atom
			g.Defs[n], t.Atom.Names = &t, append(t.Atom.Names, &t)
		}
	}
	c := &copier{name: func(n string) string { return n }, atoms: map[*Atom]*Atom{}, syms: map[*Sym]*Sym{}}
	extern := map[string]*Sym{}
	g.syms(func(s *Sym) {
		if s.Atom == nil {
			extern[s.Name] = s
		}
	})
	g.Is.syms(func(s *Sym) {
		switch now := g.Defs[s.Name]; {
		case s.Name == "" || s.Atom != nil && g.Is.Defs[s.Name] != s:
		case now != nil:
			c.syms[s] = now
		case extern[s.Name] != nil:
			c.syms[s] = extern[s.Name]
		}
	})
	ours := map[*Atom]bool{}
	for _, a := range g.Is.Atoms {
		if s := g.Defs[a.Name()]; a.Name() != "" && !g.taken[a] && s != nil && s.Atom != nil {
			c.atoms[a] = s.Atom
			ours[a] = true
		}
	}
	instead := map[*Atom]*Atom{}
	for a := range g.taken {
		b := c.atom(a)
		if s := g.Defs[a.Name()]; s != nil {
			instead[s.Atom] = b
		}
	}
	c.finish()
	records := map[*Record]*Record{}
	record := func(r *Record) *Record {
		if r != nil && records[r] == nil {
			records[r] = &Record{Data: r.Data, Relocs: c.relocs(r.Relocs)}
			c.finish()
		}
		return records[r]
	}
	for a := range g.taken {
		for _, fr := range g.Is.Frames[a] {
			g.Frames[c.atoms[a]] = append(g.Frames[c.atoms[a]], &Frame{Func: c.atoms[a], CIE: record(fr.CIE), FDE: record(fr.FDE)})
		}
	}

	g.syms(func(s *Sym) {
		if b := instead[s.Atom]; b != nil && s.Name == "" {
			s.Atom = b
		}
	})
	for n, s := range g.Defs {
		if b := instead[s.Atom]; b != nil {
			if d := g.Is.Defs[n]; d == nil && g.Is.Defs[alias(n)] != nil && c.atoms[g.Is.Defs[alias(n)].Atom] == b {
				s.Atom, b.Names = b, append(b.Names, s)
			} else if d == nil || c.atoms[d.Atom] != b {
				return n + " is somewhere else now"
			}
		}
	}
	for n, s := range g.Is.Defs {
		if s.Atom != nil && g.taken[s.Atom] {
			now := c.sym(s)
			*now = *s
			now.Atom = c.atoms[s.Atom]
			g.Defs[n] = now
		}
	}
	c.finish()
	g.describe(c.atoms, ours)
	for i, a := range g.Atoms {
		if b := instead[a]; b != nil {
			g.Atoms[i] = b
			delete(g.Frames, a)
		}
	}
	for _, a := range g.Is.Atoms {
		b := c.atoms[a]
		if b == nil || ours[a] {
			continue
		}
		if a.Name() != "" && !g.taken[a] {
			return "only the part has " + a.Name()
		}
		b.Addr = a.Addr + uint64(len(g.homes))*home
		if s := g.base.Defs[a.Name()]; s == nil || s.Atom == nil {
			g.Atoms = append(g.Atoms, b)
		}
	}
	for a := range g.taken {
		for _, r := range a.Relocs {
			t := r.Sym.Atom
			if t == nil || !ours[t] {
				continue
			}
			if now := c.atoms[t]; t.Kind != now.Kind || !sameSize(g.File, t, now) {
				return t.Name() + " differs"
			} else if t.Kind == Text && g.Is.At(a, r, r.Sym) != 0 && !r.Sym.Thunk() {
				return a.Name() + " refers to the middle of " + t.Name()
			}
		}
		if g.Fingerprint(c.atoms[a]) != g.Is.Fingerprint(a) {
			return a.Name() + " uses something that differs"
		}
	}
	return ""
}

// drop removes what nothing uses anymore.
func (g *graft) drop() string {
	gone := map[*Atom]bool{}
	for _, n := range g.gone {
		if s := g.Defs[n]; s != nil && s.Atom != nil {
			gone[s.Atom] = true
		}
	}
	used := map[*Atom]bool{}
	for _, a := range g.base.Atoms {
		g.base.leadsFrom(a, func(t *Atom) { used[t] = true })
	}
	if len(g.base.Atoms) > len(g.Atoms) {
		return "it has fewer parts"
	}
	for i, a := range g.base.Atoms { // the copy has them in the same order
		if a.Name() == "" && a.Kind != Init && used[a] {
			gone[g.Atoms[i]] = true
		}
	}
	var todo []*Atom
	for _, a := range g.Atoms {
		if !gone[a] {
			todo = append(todo, a)
		}
	}
	for len(todo) > 0 {
		a := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		g.leadsFrom(a, func(t *Atom) {
			if gone[t] {
				delete(gone, t)
				todo = append(todo, t)
			}
		})
	}
	for _, n := range g.gone {
		if s := g.Defs[n]; s != nil && s.Atom != nil && !gone[s.Atom] && s.Atom.Kind == Text && (filepath.Clean(g.base.Places[n].File) == g.Source || g.base.Places[n].File == "") {
			return "only another file uses " + n // and the part doesn't say what it is now
		}
	}
	g.Atoms = slices.DeleteFunc(g.Atoms, func(a *Atom) bool { return gone[a] })
	maps.DeleteFunc(g.Defs, func(n string, s *Sym) bool { return gone[s.Atom] })
	maps.DeleteFunc(g.Frames, func(a *Atom, _ []*Frame) bool { return gone[a] })
	return ""
}

// leadsFrom calls do with each atom that one refers to.
func (f *File) leadsFrom(a *Atom, do func(*Atom)) {
	each := func(rs []Reloc) {
		for _, r := range rs {
			for _, s := range []*Sym{r.Sym, r.Sub} {
				if s != nil && s.Atom != nil && s.Atom != a {
					do(s.Atom)
				}
			}
		}
	}
	each(a.Relocs)
	for _, fr := range f.Frames[a] {
		if fr.CIE != nil {
			each(fr.CIE.Relocs)
		}
		each(fr.FDE.Relocs)
	}
}

// about has what the debug information says about functions follow the edit.
func (g *graft) about() {
	g.Places, g.Inlined = follow(g, func(f *File) map[string]Place { return f.Places }), follow(g, func(f *File) map[string][]Place { return f.Inlined })
	g.Lambdas = follow(g, func(f *File) map[string]Lambda { return f.Lambdas })
}

func follow[T any](g *graft, of func(*File) map[string]T) map[string]T {
	out, was, is := maps.Clone(of(g.base)), of(g.Was), of(g.Is)
	if out == nil {
		out = map[string]T{}
	}
	for n := range was {
		s := g.Was.Defs[n]
		if _, ok := is[n]; !ok && (s == nil || g.Defs[n] == nil) {
			delete(out, n)
		}
	}
	for n, v := range is {
		if s := g.Is.Defs[n]; s == nil || s.Atom == nil || !g.left(s.Atom) {
			out[n] = v
		}
	}
	for n := range out {
		if v, ok := is[alias(n)]; ok {
			out[n] = v
		}
	}
	return out
}

// describe has debuggers read about the new code. Nothing else of the file is loaded with it.
func (g *graft) describe(atoms map[*Atom]*Atom, ours map[*Atom]bool) {
	read := g.Is.Sections
	g.Sections = nil
	if read == nil {
		return
	}
	g.Path = g.Is.Path
	to := g.File
	// stays is a function that isn't loaded. In Mach-O, the others are found from it.
	var stays func(a *Atom) *Atom
	stays = func(a *Atom) *Atom {
		b := *a
		b.at = func(off uint64) (*Atom, uint64) {
			t, off := a.at(off)
			if t != nil && t.Kind == Text && (ours[t] || atoms[t] == nil) {
				return stays(t), off
			}
			return atoms[t], off
		}
		return &b
	}
	g.Sections = func() ([]DebugSection, error) {
		g.Is.Path = to.Path
		out, err := read()
		for _, d := range out {
			for i, r := range d.Relocs {
				if r.Sym == nil || r.Sym.Atom == nil {
					continue
				}
				s, a := *r.Sym, r.Sym.Atom
				if s.Atom = atoms[a]; a.Kind == Text && a.at != nil && (ours[a] || s.Atom == nil) {
					s = Sym{Atom: stays(a), Off: s.Off}
				} else if ours[a] && a.Kind == Text {
					s = Sym{}
				}
				d.Relocs[i].Sym = &s
			}
		}
		return out, err
	}
}

// home is how far apart the addresses in the debug information of two files are.
const home = 1 << 56

// DebugOf returns the debug information of the file that an atom comes from,
// and its address there.
func (f *File) DebugOf(a *Atom) (*dwarf.Data, uint64, error) {
	n := a.Addr / home
	if n == 0 {
		d, err := f.Debug()
		return d, a.Addr, err
	}
	if n > uint64(len(f.homes)) {
		return nil, 0, errors.New("no debug information")
	}
	h := *f.homes[n-1]
	if h.Later != nil {
		h.raw = h.Later()
	}
	d, err := h.Debug()
	return d, a.Addr % home, err
}
