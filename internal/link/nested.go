package link

import (
	"maps"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// nested is for gcc's functions inside of others, which use the frame of the one
// around them. If that one changed, its old code has to go on with the old ones,
// so the new code gets its own.
func (l *linker) nested(source string, old, new *obj.File) {
	if l.Optimised[source] {
		return // it refuses what old code that runs may call
	}
	for _, n := range slices.Sorted(maps.Keys(new.Nested)) {
		a := new.Defs[n].Atom
		k := l.was(source, a)
		if k != nil && l.moved[k] == "" && reframed(old, new, n) {
			l.moved[k] = n
			l.patch.Nested = append(l.patch.Nested, Redirect{At: k.Addr, Name: n, Source: source})
			l.load(new, source, a)
		}
	}
}

// reframed reports whether the old frames may not fit a function's new code: one
// around it changed, or is unknown.
func reframed(old, new *obj.File, name string) bool {
	for n := name; ; {
		is, nested := new.Nested[n]
		switch {
		case !nested:
			return false
		case old.Nested[n] != is:
			return true
		case is.In == "":
			return differs(old, new, name)
		case differs(old, new, is.In):
			return true
		}
		n = is.In
	}
}

func differs(old, new *obj.File, name string) bool {
	was := old.Defs[name]
	return was == nil || old.Fingerprint(was.Atom) != new.Fingerprint(new.Defs[name].Atom)
}
