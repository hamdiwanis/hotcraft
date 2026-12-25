package link

import (
	"fmt"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Renewed tells versions of a function apart whose code is the same: by
// offset, the patch that gave something it refers to its present address.
// Constants of the same file don't count, as the code's fingerprint has them.
func (p *Program) Renewed(source string, a *obj.Atom) map[uint64]int {
	return p.renewed(source, a, func(k *Known) int { return k.since })
}

// Version is the fingerprint of a function, with what Renewed says.
func (p *Program) Version(source string, f *obj.File, a *obj.Atom) string {
	return version(f.Fingerprint(a), p.Renewed(source, a))
}

func (p *Program) renewed(source string, a *obj.Atom, since func(*Known) int) map[uint64]int {
	var last func(r obj.Reloc, depth int) int
	last = func(r obj.Reloc, depth int) (n int) {
		for _, s := range []*obj.Sym{r.Sym, r.Sub} {
			if s != nil && s.Atom != nil && s.Atom.Kind == obj.ROData {
				for _, r := range s.Atom.Relocs {
					if depth < 8 {
						n = max(n, last(r, depth+1))
					}
				}
			} else if k := p.present(source, s); k != nil {
				n = max(n, since(k))
			}
		}
		return n
	}
	out := map[uint64]int{}
	if a == nil {
		return out
	}
	for _, r := range a.Relocs {
		if n := last(r, 0); n > 0 {
			out[r.Off] = n
		}
	}
	return out
}

func version(fp string, renewed map[uint64]int) string {
	if len(renewed) == 0 {
		return fp
	}
	return fmt.Sprint(fp, renewed)
}

// present returns what the program has for a symbol of a file, or nil.
func (p *Program) present(source string, s *obj.Sym) *Known {
	if s == nil {
		return nil
	}
	if s.Atom != nil {
		return p.find(source, s.Atom)
	}
	return p.Globals[s.Name]
}
