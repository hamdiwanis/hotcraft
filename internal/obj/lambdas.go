package obj

import (
	"maps"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
)

// LambdasByID returns what is known about each lambda, even if only functions
// made for it have a symbol.
func (f *File) LambdasByID() map[string]Lambda {
	out := map[string]Lambda{}
	for _, name := range slices.Sorted(maps.Keys(f.Lambdas)) {
		if p := f.symbol(name); p.Body != nil {
			out[p.Body.ID(own)] = f.Lambdas[name]
		} else if about := f.About(name); len(about) == 1 {
			for id := range about {
				out[id] = f.Lambdas[name]
			}
		}
	}
	return out
}

// About returns the unnamed types that a symbol is made for by ID, with the
// scope of each: a lambda in a lambda, but not the one around it.
func (f *File) About(name string) map[string]string {
	p, out := f.symbol(name), map[string]string{}
	for i, u := range p.types {
		around := slices.ContainsFunc(p.types, func(o *mangle.Unnamed) bool {
			other := func(x *mangle.Unnamed) int {
				if x.ID(own) == p.ids[i] {
					return x.Number + 1
				}
				return x.Number
			}
			return o.ID(own) != p.ids[i] && o.Scope(other) != o.Scope(own)
		})
		if !around {
			out[p.ids[i]] = u.Scope(own)
		}
	}
	return out
}
