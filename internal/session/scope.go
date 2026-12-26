package session

import (
	"maps"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// linked is what a file says about the libraries that it was linked with.
type linked struct {
	needs []string
	own   string // the name that others know it by, or empty
}

// loads finds the libraries that came with one that dlopen loaded, or with the program.
type loads struct {
	all  []agent.Loaded
	says func(agent.Loaded) linked
}

func (s *Session) loads() loads {
	if s.linked == nil {
		s.linked = map[uint64]linked{}
	}
	return loads{s.loaded, func(l agent.Loaded) linked {
		v, ok := s.linked[l.ID]
		if !ok {
			path := l.Path
			if l.From == s.Conn.Exe {
				path = s.exe.path
			}
			v.needs, v.own = image.Needs(path)
			s.linked[l.ID] = v
		}
		return v
	}}
}

// needs returns the libraries that one was linked with, and those that they need.
func (g loads) needs(l agent.Loaded) (first, all map[uint64]bool) {
	first, all = map[uint64]bool{}, map[uint64]bool{}
	todo := []agent.Loaded{l}
	for i := 0; i < len(todo); i++ {
		for _, n := range g.says(todo[i]).needs {
			for _, o := range g.all {
				if o.ID == l.ID || filepath.Base(n) != filepath.Base(o.Path) && n != g.says(o).own {
					continue
				}
				first[o.ID] = first[o.ID] || i == 0
				if !all[o.ID] {
					all[o.ID] = true
					todo = append(todo, o)
				}
			}
		}
	}
	return first, all
}

// near says whether the loader has two libraries of dlopen use one copy of
// something weak. It looks into the library that the program asked for, then
// into those that this one needs, unless they were there before.
func (g loads) near(a, b uint64) link.Bond {
	bond := link.Two
	for _, root := range g.all {
		_, with := g.needs(root)
		with[root.ID] = true
		if !with[a] || !with[b] {
			continue
		}
		switch before := func(id uint64) bool { return id < root.ID }; {
		case !before(a) && !before(b):
			return link.One
		case before(a) != before(b) && a != root.ID && b != root.ID:
			bond = link.Doubtful
		}
	}
	return bond
}

// under reports whether a library was linked with another one, which stays as long.
func (g loads) under(id, user uint64) bool {
	i := slices.IndexFunc(g.all, func(l agent.Loaded) bool { return l.ID == user })
	if i < 0 {
		return false
	}
	_, all := g.needs(g.all[i])
	return all[id]
}

// locate finds out where the loader looks for what a library defines.
func (s *Session) locate(m *module) {
	p, names := m.prog, m.im.Library.Names
	p.Name, p.Loaded, p.New = m.name(), m.at.ID, true
	for _, f := range p.Objects {
		for n, d := range f.Defs {
			if d.Atom != nil && d.Global && !d.Hidden && (!d.Weak || runtime.GOOS != "darwin") && p.Globals[n] != nil && !names[n] && !names[d.Raw] {
				p.Odd = true
			}
		}
	}
	p.Odd = p.Odd || m.im.Library.Symbolic
	g := s.loads()
	if i := slices.IndexFunc(g.all, func(l agent.Loaded) bool { return l.From == s.Conn.Exe }); i >= 0 {
		first, all := g.needs(g.all[i])
		if first[m.at.ID] {
			p.Scope = link.Linked
			return
		} else if all[m.at.ID] {
			p.Scope = link.Needed
			return
		}
	}
	p.Scope = link.Opened
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if y := m.im.Globals[n]; y.TLS || y.Picks || y.Addr == 0 {
			continue
		}
		at, err := s.Conn.Dlsym(n)
		if err != nil {
			break
		} else if at == 0 {
			return
		} else if at >= m.at.From && at < m.at.To {
			p.Scope = link.Global
			return
		}
	}
	p.Odd = true
}
