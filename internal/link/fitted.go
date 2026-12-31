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
	return !l.Optimised[source] && !k.jumps && l.written[k.Addr] == nil
}

// refit replaces the fitted functions that call one that changes, and those that
// new fitted code calls. It reports whether there were any.
func (l *linker) refit() bool {
	n := len(l.funcs)
	for _, c := range l.changes {
		old := l.Objects[c.Source]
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
	s, k := c.New.Defs[name], l.known(c.Source, name)
	if s != nil && s.Atom != nil && k != nil && l.moved[k] == "" && l.built(c.Source, k) {
		l.change(k, c.Source, c.Source, c.New, s.Atom)
	}
}
