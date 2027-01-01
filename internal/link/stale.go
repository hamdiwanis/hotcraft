package link

import (
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// If a function only computes a result, a compiler may call it once before a
// loop, or use the result of an earlier call again. A caller that is running
// then goes on with what the old code gave, although a new build has the same
// code for that caller.

// stale lists where no thread may be, in the callers of such functions that
// change. For one in another file, the compiler only knows what its declaration
// says.
func (l *linker) stale(replaced map[*Known]bool) {
	for source, f := range l.Objects {
		if f == nil || l.Foreign[source] != "" || !l.Optimised[source] && !slices.ContainsFunc(f.Atoms, func(a *obj.Atom) bool { return a.Fitted }) {
			continue
		}
		if len(f.Declared.Fixed()) > 0 || slices.ContainsFunc(l.funcs, func(c swap) bool { return c.source == source }) {
			l.staleIn(source, replaced)
		}
	}
}

func (l *linker) staleIn(source string, replaced map[*Known]bool) {
	old := l.Objects[source]
	fixed := old.Declared.Fixed()
	varies := map[string]bool{}
	other := func(s *obj.Sym) bool {
		if s.Atom != nil || !decl.Has(fixed, s.Name) {
			return false
		}
		if _, ok := varies[s.Name]; !ok {
			varies[s.Name] = l.varies(s.Name, replaced)
		}
		return varies[s.Name]
	}
	calls := map[*obj.Atom]bool{} // one of those
	var funcs []*obj.Atom
	for _, a := range old.Atoms {
		if a.Kind == obj.Text && a.Name() != "" && !obj.IsPart(a.Name()) {
			funcs, calls[a] = append(funcs, a), slices.ContainsFunc(outside(a), other)
		}
	}
	changed := map[*obj.Atom]bool{} // results of these may be others now
	for more := true; more; {
		more = false
		for _, a := range funcs {
			is := calls[a] || replaced[l.named(source, a)]
			for _, t := range obj.Calls(a) {
				is = is || changed[t]
			}
			if is && !changed[a] && old.Returns(a) && (decl.Has(fixed, a.Name()) || l.pure(old, a, map[*obj.Atom]bool{})) {
				changed[a], more = true, true
			}
		}
	}
	for _, a := range funcs {
		k := l.named(source, a)
		if k == nil || replaced[k] || !l.Fitted(source, a.Name()) {
			continue
		}
		of := ""
		call := func(s *obj.Sym) bool {
			is := s.Atom != nil && (changed[s.Atom] || changed[atomOf(old, s.Atom.Name())]) || other(s)
			if is {
				of = s.Name
				if s.Atom != nil {
					of = s.Atom.Name()
				}
			}
			return is
		}
		pieces, parts := old.Past(a, call)
		if of != "" && !l.cameFrom(source, a.Name(), k, func(f *obj.File, a *obj.Atom, shifts []obj.Shift) {
			pieces, parts = f.Past(a, call)
			for i, p := range pieces {
				pieces[i] = [2]uint64{uint64(obj.Shifted(shifts, int(p[0]), false)), uint64(obj.Shifted(shifts, int(p[1]), true))}
			}
		}) {
			pieces, parts = [][2]uint64{{0, max(k.Size, 1) - 1}}, true
		}
		now := l.retire(swap{k, &place{atom: a}, source})
		if of != "" && l.built(source, k) {
			pieces, parts = [][2]uint64{{0, max(k.Size, 1) - 1}}, true
		}
		at := k.Addr
		if k.jumps {
			at = now.spans[0].From
		}
		for _, p := range pieces {
			l.patch.Avoid = append(l.patch.Avoid, Span{at + p[0], at + p[1] + 1, a.Name(), of})
		}
		if parts {
			for _, s := range now.spans[1:] {
				s.Result = of
				l.patch.Avoid = append(l.patch.Avoid, s)
			}
		}
	}
}

// outside lists what a function and its parts refer to in other files.
func outside(a *obj.Atom) (out []*obj.Sym) {
	for _, r := range a.Relocs {
		if t := r.Sym.Atom; t == nil {
			out = append(out, r.Sym)
		} else if obj.IsPart(t.Name()) && !obj.IsPart(a.Name()) {
			out = append(out, outside(t)...)
		}
	}
	return out
}

// varies reports whether a function of another file changes, or one that it
// calls, directly or through others.
func (l *linker) varies(name string, replaced map[*Known]bool) bool {
	type in struct {
		*linker
		source string
		atom   *obj.Atom
	}
	names, atoms := map[string]bool{name: true}, map[*obj.Atom]bool{}
	var todo []in
	add := func(name string) {
		for _, p := range append([]*linker{l}, l.peers...) {
			for source, f := range p.Objects {
				if d := f.Defs[name]; d != nil && d.Global && d.Atom != nil {
					todo = append(todo, in{p, source, d.Atom})
				}
			}
		}
	}
	for add(name); len(todo) > 0; {
		f := todo[0]
		todo = todo[1:]
		if atoms[f.atom] {
			continue
		}
		atoms[f.atom] = true
		if k := f.named(f.source, f.atom); k != nil && replaced[k] {
			return true
		}
		for _, t := range obj.Calls(f.atom) {
			todo = append(todo, in{f.linker, f.source, t})
		}
		for _, s := range outside(f.atom) {
			if !names[s.Name] {
				names[s.Name] = true
				add(s.Name)
			}
		}
	}
	return false
}

// pure reports whether a function may only compute a result, as far as its old
// code shows. seen has the answers so far.
func (l *linker) pure(f *obj.File, a *obj.Atom, seen map[*obj.Atom]bool) bool {
	if is, ok := seen[a]; ok {
		return is
	}
	writes, calls := f.Effects(a)
	seen[a] = !writes
	for _, s := range calls {
		if !seen[a] {
			break
		}
		seen[a] = s != nil && l.pureCall(f, s, seen)
	}
	return seen[a]
}

// pureCall is about all modules that have the function: the loader may have taken any.
func (l *linker) pureCall(f *obj.File, s *obj.Sym, seen map[*obj.Atom]bool) bool {
	if decl.Has(f.Declared.Fixed(), s.Name) {
		return true
	}
	if s.Atom != nil {
		return l.pure(f, s.Atom, seen)
	}
	found := false
	for _, p := range append([]*linker{l}, l.peers...) {
		for _, f := range p.Objects {
			if d := f.Defs[s.Name]; d != nil && d.Global && d.Atom != nil {
				if found = true; l.pure(f, d.Atom, seen) {
					return true
				}
			}
		}
	}
	return !found && (obj.Pure(s) || obj.NeverReturns(s))
}
