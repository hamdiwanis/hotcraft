package link

import (
	"maps"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// hcc compiles a file that isn't optimised with more options than the build.
// With -fPIC, for one, a function needs other registers. So the program's own
// code of a fitted function may rely on what no object file shows, such as the
// registers that a function leaves alone, and the new code on what the program's
// doesn't do.

// built reports whether a function still has the code of such a build.
func (l *linker) built(source string, k *Known) bool {
	return !l.Optimised[source] && l.original(k)
}

// original reports whether a function has the code of the build.
func (l *linker) original(k *Known) bool { return !k.jumps && l.written[k.Addr] == nil }

// newest is for Rebuilt.
func (l *linker) newest(c Change, name string) (*obj.File, *obj.Atom) {
	k := l.known(c.Source, name)
	if k != nil && l.original(k) && !slices.ContainsFunc(l.funcs, func(f swap) bool { return f.k == k }) {
		return nil, nil
	}
	return c.New, atomOf(c.New, name)
}

// refit replaces the fitted functions that call one that changes, and those that
// new fitted code calls. It reports whether there were any.
func (l *linker) refit() bool {
	n := len(l.funcs)
	for _, c := range l.changes {
		old := l.Objects[c.Source]
		if r := l.Rebuilt[c.Source]; r != nil && c.New != nil {
			for _, n := range r.upset(func(n string) (*obj.File, *obj.Atom) { return l.newest(c, n) }, l.Library) {
				l.renew(c, n)
			}
		}
		if c.New == nil || old == nil || !slices.ContainsFunc(old.Atoms, func(a *obj.Atom) bool { return a.Fitted }) {
			continue
		}
		edited := func(n string) bool { k := l.known(c.Source, n); return k != nil && l.edited[k] }
		for _, a := range old.Atoms {
			if a.Kind == obj.Text && l.Fitted(c.Source, a.Name()) && slices.ContainsFunc(slices.Collect(maps.Keys(calledBy(old, a))), edited) {
				l.replace(c, a.Name())
			}
		}
	}
	for _, pl := range slices.Clone(l.order) {
		if !pl.atom.Fitted {
			continue
		}
		for _, c := range l.changes {
			if c.New != pl.file {
				continue
			}
			for _, t := range obj.Calls(pl.atom) {
				if t.Fitted && !t.Names[0].Global {
					l.replace(c, t.Name())
				}
			}
		}
	}
	return len(l.funcs) > n
}

func (l *linker) replace(c Change, name string) {
	if k := l.known(c.Source, name); k != nil && l.built(c.Source, k) {
		l.renew(c, name)
	}
}

func (l *linker) renew(c Change, name string) {
	s, k := c.New.Defs[name], l.known(c.Source, name)
	if k == nil {
		l.reason("the program has no copy of %s that can be replaced", name)
	}
	if s != nil && s.Atom != nil && k != nil && l.moved[k] == "" {
		l.change(k, c.Source, c.Source, c.New, s.Atom)
	}
}
