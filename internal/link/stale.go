package link

import (
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// If a function only computes a result, a compiler may call it once before a
// loop, or use the result of an earlier call again. A caller that is running
// then goes on with what the old code gave, although a new build has the same
// code for that caller.

// stale lists where no thread may be, in the callers of such functions that
// change.
func (l *linker) stale(source string, replaced map[*Known]bool) {
	old := l.Objects[source]
	var funcs []*obj.Atom
	for _, a := range old.Atoms {
		if a.Kind == obj.Text && a.Name() != "" && !obj.IsPart(a.Name()) {
			funcs = append(funcs, a)
		}
	}
	changed := map[*obj.Atom]bool{} // results of these may be others now
	for more := true; more; {
		more = false
		for _, a := range funcs {
			is := replaced[l.find(source, a)]
			for _, t := range obj.Calls(a) {
				is = is || changed[t]
			}
			if is && !changed[a] && old.Returns(a) && l.pure(old, a) {
				changed[a], more = true, true
			}
		}
	}
	if len(changed) == 0 {
		return
	}
	for _, a := range funcs {
		k := l.find(source, a)
		if k == nil || replaced[k] {
			continue
		}
		of := ""
		pieces, parts := old.Past(a, func(s *obj.Sym) bool {
			if is := changed[s.Atom]; is {
				of = s.Atom.Name()
				return true
			}
			return false
		})
		now := l.retire(swap{k, &place{atom: a}, source})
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

// pure reports whether a function may only compute a result, as far as its old
// code shows.
func (l *linker) pure(f *obj.File, a *obj.Atom) bool {
	type at struct {
		file *obj.File
		atom *obj.Atom
	}
	todo, seen := []at{{f, a}}, map[*obj.Atom]bool{a: true}
	for i := 0; i < len(todo); i++ {
		writes, calls := todo[i].file.Effects(todo[i].atom)
		if writes {
			return false
		}
		for _, s := range calls {
			if s == nil {
				return false
			}
			next := at{todo[i].file, s.Atom}
			if s.Atom == nil {
				next = at{}
				for _, p := range append([]*linker{l}, l.peers...) {
					for _, f := range p.Objects {
						if d := f.Defs[s.Name]; next.atom == nil && d != nil && d.Global && d.Atom != nil {
							next = at{f, d.Atom}
						}
					}
				}
			}
			switch {
			case next.atom == nil && !obj.Pure(s) && !obj.NeverReturns(s):
				return false
			case next.atom != nil && !seen[next.atom]:
				seen[next.atom] = true
				todo = append(todo, next)
			}
		}
	}
	return true
}
