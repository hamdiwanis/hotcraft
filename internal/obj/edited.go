package obj

import (
	"io"
	"maps"
	"slices"
	"strings"
)

// Edited returns the functions that differ between two compiles of a source, if
// their code is all that does. Each has one body, which only this source can
// have, and refers to nothing that known doesn't tell and the old file had not.
func Edited(a, b *File, known func(name string) bool) (names []string, ok bool) {
	if a.ExecStack != b.ExecStack || !slices.Equal(a.Startup(), b.Startup()) ||
		!slices.Equal(a.Exits(), b.Exits()) || !slices.Equal(a.Elsewhere(), b.Elsewhere()) || !maps.EqualFunc(a.Lambdas, b.Lambdas, sameLambda) {
		return nil, false
	}
	for _, f := range [2][2]*File{{a, b}, {b, a}} {
		for n, s := range f[0].Defs {
			if o := f[1].Defs[n]; s.Atom != nil && !numberedByOrder(n) && !f[0].again(n) && (o == nil || o.Atom == nil || o.Global != s.Global || o.Weak != s.Weak || o.Hidden != s.Hidden) {
				return nil, false
			}
		}
	}
	used := map[string]bool{}
	for _, at := range a.Atoms {
		for _, r := range at.Relocs {
			used[r.Sym.Name] = true
		}
	}
	for n, s := range b.Defs {
		if s.Atom == nil || numberedByOrder(n) || b.again(n) || a.Fingerprint(a.Defs[n].Atom) == b.Fingerprint(s.Atom) {
			continue
		}
		is, was := s.Atom, a.Defs[n].Atom
		if is.Kind != Text || was.Kind != Text || !b.simple(s) || !a.simple(a.Defs[n]) || !maps.Equal(a.Once(was), b.Once(is)) || !slices.Equal(a.catches(was), b.catches(is)) {
			return nil, false
		}
		for _, r := range is.Relocs {
			if r.Sym.Atom == nil && !used[r.Sym.Name] && !known(r.Sym.Name) {
				return nil, false
			}
		}
		names = append(names, n)
	}
	slices.Sort(names)
	return names, true
}

// sameLambda leaves out where a lambda is.
func sameLambda(a, b Lambda) bool { return a.Captures == b.Captures && a.Text == b.Text }

// again reports whether a name is gcc's second one for a function that others
// can use, by which its own file calls it.
func (f *File) again(name string) bool {
	first, _, ok := strings.Cut(name, ".localalias")
	is, of := f.Defs[name], f.Defs[first]
	return ok && of != nil && is != nil && is.Atom != nil && is.Atom == of.Atom && is.Off == of.Off
}

// simple reports whether a function has nothing to do with others.
func (f *File) simple(s *Sym) bool {
	of, _ := Coroutine(s.Name)
	_, lambda := f.Lambdas[s.Name]
	others := slices.ContainsFunc(s.Atom.Names, func(o *Sym) bool { return o != s && !f.again(o.Name) })
	return !s.Weak && !s.Picks && s.Off == 0 && !others && s.Atom.Group == "" && len(f.Parts(s.Atom)) <= 1 &&
		strings.TrimPrefix(s.Name, "_") != "main" && !IsPart(s.Name) && !IsCoroutine(s.Name) && of == "" && !lambda && len(f.Mentions(s.Name)) == 0
}

// catches lists the types in a function's exception table. It starts with an
// empty one if there is a table.
func (f *File) catches(a *Atom) (out []string) {
	for _, fr := range f.Frames[a] {
		for _, r := range fr.FDE.Relocs {
			if r.Sym == nil || r.Sym.Atom == nil || !strings.Contains(r.Sym.Atom.Section, "gcc_except_tab") {
				continue
			}
			out = append(out, "")
			for _, t := range r.Sym.Atom.Relocs {
				if t.Sym.Atom != a {
					out = append(out, f.caught(&text{Writer: io.Discard}, t))
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
