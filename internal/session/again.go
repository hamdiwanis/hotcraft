package session

import "slices"

// Dir is the session's folder. Only the user can enter it.
func (s *Session) Dir() string { return s.tmp }

// Changed reports whether the program's file isn't the build that was started
// last.
func (s *Session) Changed(exe string) bool { return versions([]string{exe})[exe] != s.exe }

// unpatch goes back to the program as it was built. The next save brings the
// patches back.
func (s *Session) unpatch() {
	for _, u := range slices.Clone(s.units) {
		if u.optimised != nil {
			v := u.as(*u.optimised, nil)
			v.types, v.pending = v.first, true
			s.exchange(u, v)
			continue
		}
		live := s.prog.Objects[u.Source]
		u.pending = u.pending || live != s.built.Objects[u.Source] && live == u.last.file
		u.types = u.first
	}
	s.prog, s.replaced = s.built.Clone(), nil
}
