package session

import (
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/layout"
)

// Dir is the session's folder. Only the user can enter it.
func (s *Session) Dir() string { return s.tmp }

// Changed reports whether the program's file isn't the build that was started
// last.
func (s *Session) Changed(exe string) bool { return versions([]string{exe})[exe] != s.file }

// unpatch goes back to the program as it was built. The next save brings the
// patches back.
func (s *Session) unpatch() {
	for _, u := range slices.Clone(s.units) {
		if u.optimised != nil {
			v := u.as(*u.optimised, nil)
			v.pending = true
			s.exchange(u, v)
		}
	}
	n := &s.around
	for _, p := range n.left {
		if src := p.unit.Source; s.exe.parts[src] == nil {
			s.exe.parts[src] = p
		}
	}
	n.gone, n.left, s.exe.past = nil, nil, map[string]layout.Types{}
	for src, p := range s.exe.parts {
		u, live := p.unit, s.exe.prog.Objects[src]
		u.pending = u.pending || live != s.built.Objects[src] && live.Compiled() == u.last.file
		p.types = p.first
		if s.built.Objects[src] == nil && s.built.Unsure[src] == nil {
			delete(s.exe.parts, src) // it came after the build
		} else if back := s.ownUnit(src); back != nil {
			p.unit = back
		} else {
			n.gone = append(n.gone, u)
		}
	}
	s.exe.prog, s.exe.armed, s.replaced = s.built.Clone(), 0, nil
}
