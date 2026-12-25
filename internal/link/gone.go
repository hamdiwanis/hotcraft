package link

import (
	"cmp"
	"maps"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Gone is a function that the program has, but its source file no longer does.
type Gone struct{ Name, Source string }

// past is what replaced objects say about functions that may still run.
type past struct {
	gone  map[Gone]*Known
	held  map[pointer]bool
	calls map[*Known][]*Known // by functions that are gone
	lost  map[Gone]*Known     // functions that the program may have
	went  map[Gone]*Known     // unexported ones that are in another file now
}

type pointer struct {
	table string // of virtual functions, or ""
	to    *Known
}

// Held returns the functions that no source has after these changes, and that
// the program may still call through a pointer.
func (p *Program) Held(changes []Change) (out []Gone) {
	h := past{maps.Clone(p.past.gone), maps.Clone(p.past.held), maps.Clone(p.past.calls), maps.Clone(p.past.lost), p.past.went}
	now := maps.Clone(p.Objects)
	for _, c := range changes {
		if now[c.Source] = c.New; c.New == nil {
			delete(now, c.Source)
			c.New = &obj.File{}
		}
		p.note(&h, c)
	}
	for source, f := range p.Objects {
		if now[source] == f {
			p.note(&h, Change{Source: source, New: f})
		}
	}
	held, has := map[*Known]bool{}, map[*Known]bool{}
	for source, f := range now {
		for _, a := range f.Atoms {
			has[p.recall(&h, source, a)] = true
		}
	}
	var hold func(k *Known)
	hold = func(k *Known) {
		if held[k] || has[k] {
			return
		}
		held[k] = true
		for _, to := range h.calls[k] {
			hold(to)
		}
	}
	for r := range h.held {
		hold(r.to)
	}
	for g, k := range h.gone {
		if held[k] {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b Gone) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Source, b.Source)) })
	return out
}

func (p *Program) recall(h *past, source string, a *obj.Atom) *Known {
	k, g := p.find(source, a), Gone{a.Name(), source}
	if k == nil {
		k = h.went[g]
	}
	if k == nil && a.Kind == obj.Text && p.Partial[source] && p.absent[source][g.Name] {
		if h.lost[g] == nil {
			h.lost[g] = &Known{}
		}
		return h.lost[g]
	}
	return k
}

// note adds what is lost when a change replaces an object.
func (p *Program) note(h *past, c Change) {
	if h.held == nil {
		*h = past{map[Gone]*Known{}, map[pointer]bool{}, map[*Known][]*Known{}, map[Gone]*Known{}, h.went}
	}
	table := func(a *obj.Atom) string {
		if n := a.Name(); !obj.IsVTable(n) {
			return ""
		} else if a.Names[0].Global {
			return n
		} else {
			return c.Source + " " + n
		}
	}
	fresh := map[string]bool{} // the program makes the objects with these tables again
	for _, a := range c.Fresh {
		fresh[table(a)] = true
	}
	delete(fresh, "")
	maps.DeleteFunc(h.held, func(r pointer, _ bool) bool { return fresh[r.table] })
	old := p.Objects[c.Source]
	if old == nil {
		return
	}
	for _, a := range old.Atoms {
		if a.Kind == obj.Init || fresh[table(a)] {
			continue
		}
		var k *Known
		if a.Kind == obj.Text {
			k = p.recall(h, c.Source, a)
			if d := c.New.Defs[a.Name()]; k != nil && (d == nil || d.Atom == nil || p.recall(h, c.Source, d.Atom) != k) {
				h.gone[Gone{a.Name(), c.Source}], h.calls[k] = k, nil
			} else {
				k = nil
			}
		}
		for _, r := range a.Relocs {
			call := r.Kind == obj.Call32 || r.Kind == obj.Call26
			if call && k == nil {
				continue
			}
			to := p.Globals[r.Sym.Name]
			if r.Sym.Atom != nil {
				to = p.recall(h, c.Source, r.Sym.Atom)
			}
			if to != nil && call {
				h.calls[k] = append(h.calls[k], to)
			} else if to != nil {
				h.held[pointer{table(a), to}] = true
			}
		}
	}
}
