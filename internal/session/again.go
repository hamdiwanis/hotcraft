package session

import "slices"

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
	for src, p := range s.exe.parts {
		u, live := p.unit, s.exe.prog.Objects[src]
		u.pending = u.pending || live != s.built.Objects[src] && live.Compiled() == u.last.file
		p.types = p.first
	}
	s.exe.prog, s.exe.armed, s.replaced = s.built.Clone(), 0, nil
}
