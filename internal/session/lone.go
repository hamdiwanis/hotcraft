package session

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// lone is a function, or data, that the program has and no file does any more.
// What still uses it goes on with what it was.
type lone struct {
	unit     *unit
	name     string
	global   bool
	weak     bool
	code     bool
	ours     bool // it isn't from a header of a library
	from, to uint64
	uses     map[string]bool    // names
	made     map[string]version // the headers that it is from
}

func (l *lone) key() string {
	if l.global {
		return l.name
	}
	return l.unit.Source + ":" + l.name
}

// lost lists what is lone in each module after the patches. If a header changes
// now that a function was made from, it says who uses it: a build would fail, and
// the program would have two versions of the header.
func (q *search) lost(units []*unit, patches []*link.Patch) (all []map[string]*lone, why, names []string) {
	units = slices.Concat(units, q.more)
	now, v := madeFrom(units, make([]error, len(units))), q.view()
	files := map[string]*obj.File{}
	for i, m := range slices.Backward(q.mods) {
		maps.Copy(files, m.prog.Objects)
		for _, c := range q.parts[i].Changes {
			files[c.Source] = c.New
		}
	}
	objects := slices.Collect(maps.Values(files))
	for i, p := range patches {
		m, its := q.mods[i], map[string]*lone{}
		jumps := map[uint64]bool{}
		for _, r := range slices.Concat(p.Redirects, p.Originals) {
			jumps[r.At] = true
		}
		add := func(l *lone) {
			f := files[l.unit.Source]
			if !jumps[l.from] && (f == nil || f.Defs[l.name] == nil || f.Defs[l.name].Atom == nil) &&
				!(l.global && slices.ContainsFunc(objects, func(f *obj.File) bool { return defines(f, l.name) })) {
				its[l.key()] = l
			}
		}
		for _, l := range m.lone {
			add(l)
		}
		for _, c := range q.parts[i].Changes {
			if old, part := m.prog.Objects[c.Source], m.parts[c.Source]; old != nil && part != nil {
				for _, l := range left(m, part.unit, old, c.New) {
					add(l)
				}
			}
		}
		all = append(all, its)
		older := func(l *lone) bool {
			return l.code && slices.ContainsFunc(slices.Collect(maps.Keys(l.made)), func(f string) bool { is, ok := now[f]; return ok && !v.same(f, l.made[f], is) })
		}
		if !slices.ContainsFunc(slices.Collect(maps.Values(its)), older) {
			continue
		}
		strong := func(n string) bool { return its[n] != nil && its[n].code && !its[n].weak }
		for _, src := range slices.Sorted(maps.Keys(files)) {
			if files[src] == nil {
				continue
			}
			for _, n := range uses(files[src], strong) {
				if slices.ContainsFunc(slices.Collect(maps.Keys(leadTo(its, []*lone{its[n]}, nil))), older) {
					why, names = append(why, fmt.Sprintf("%s is gone, but %s still uses it", n, filepath.Base(src))), append(names, n)
				}
			}
		}
	}
	return all, why, names
}

// left returns what a source had and doesn't have now.
func left(m *module, u *unit, old, new *obj.File) (out []*lone) {
	made := maps.Clone(u.live().made)
	delete(made, u.Source)
	for _, a := range old.Atoms {
		n := a.Name()
		if n == "" || a.Kind == obj.TLS || obj.IsPart(n) || obj.IsStartup(n) || new != nil && new.Defs[n] != nil && new.Defs[n].Atom != nil {
			continue
		}
		k := m.prog.Locals[u.Source][n]
		if a.Names[0].Global {
			k = m.prog.Globals[n]
		}
		if k == nil || k.TLS {
			continue
		}
		l := &lone{unit: u, name: n, global: a.Names[0].Global, weak: a.Names[0].Weak, code: a.Kind == obj.Text, from: k.Addr, to: k.Addr + max(k.Size, 1), uses: map[string]bool{}, made: made}
		at := old.Places[n].File
		l.ours = at == "" || slices.Contains(u.live().deps, at) || at == u.Source
		l.refers(a, map[*obj.Atom]bool{a: true})
		out = append(out, l)
	}
	return out
}

func (l *lone) refers(a *obj.Atom, seen map[*obj.Atom]bool) {
	for _, r := range a.Relocs {
		for _, s := range []*obj.Sym{r.Sym, r.Sub} {
			if s == nil {
				continue
			}
			t := s.Atom
			if t == nil {
				l.uses[s.Name] = true
				continue
			}
			for _, n := range t.Names {
				l.uses[n.Name] = true
			}
			if !seen[t] && (t.Name() == "" || obj.IsPart(t.Name())) {
				seen[t] = true
				l.refers(t, seen)
			}
		}
	}
}

// leadTo returns what these lead to, and them. in has the pointers in variables.
func leadTo(all map[string]*lone, todo []*lone, in map[*lone][]*lone) map[*lone]bool {
	out := map[*lone]bool{}
	for i := 0; i < len(todo); i++ {
		l := todo[i]
		if l == nil || out[l] {
			continue
		}
		out[l] = true
		todo = append(todo, in[l]...)
		for n := range l.uses {
			todo = append(todo, all[n], all[l.unit.Source+":"+n])
		}
	}
	return out
}

// Left has functions that a source has no code for any more, and that may still
// run.
type Left struct {
	Source string
	Funcs  []string
}

// others matches functions that the compiler makes.
var others = regexp.MustCompile(`(^|::)~|::(_FUN|__invoke)\(|^(non-)?virtual thunk `)

// leftovers looks for them among those that a module didn't have before.
func (s *Session) leftovers(m *module, before map[string]*lone) (out []Left) {
	added := map[string]*lone{}
	for key, l := range m.lone {
		if before[key] == nil && l.code && l.ours {
			added[key] = l
		}
	}
	if len(added) == 0 {
		return nil
	}
	reached, by := s.reached(m), map[string][]string{}
	for _, l := range added {
		if n := demangle([]string{l.name})[0]; reached[l] && !others.MatchString(n) {
			by[l.unit.Source] = append(by[l.unit.Source], n)
		}
	}
	for _, src := range slices.Sorted(maps.Keys(by)) {
		slices.Sort(by[src])
		out = append(out, Left{src, by[src]})
	}
	return out
}

// reached returns what the program may still get to: files use it, or something
// has a pointer to it.
func (s *Session) reached(m *module) map[*lone]bool {
	var todo []*lone
	for _, o := range s.modules() {
		for _, f := range o.prog.Objects {
			for _, n := range uses(f, func(n string) bool { return m.lone[n] != nil }) {
				todo = append(todo, m.lone[n])
			}
		}
	}
	var pieces []link.Moved
	for key, l := range m.lone {
		pieces = append(pieces, link.Moved{Name: key, From: l.from, To: l.to})
	}
	found, err := s.uses(pieces)
	if errors.Is(err, agent.ErrGone) {
		return nil
	} else if err != nil {
		todo = slices.Collect(maps.Values(m.lone))
	}
	in := map[*lone][]*lone{}
	for _, u := range found {
		if u.done {
			continue
		}
		l, own := m.lone[u.What], false
		for _, o := range m.lone {
			if !o.code && u.from >= o.from && u.from < o.to {
				in[o], own = append(in[o], l), true
			}
		}
		if !own {
			todo = append(todo, l)
		}
	}
	return leadTo(m.lone, todo, in)
}
