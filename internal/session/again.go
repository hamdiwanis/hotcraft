package session

// Dir is the session's folder. Only the user can enter it.
func (s *Session) Dir() string { return s.tmp }

// Changed reports whether the program's file isn't the build that was started
// last.
func (s *Session) Changed(exe string) bool { return versions([]string{exe})[exe] != s.exe }

// unpatch goes back to the program as it was built. The next save brings the
// patches back.
func (s *Session) unpatch() {
	for _, u := range s.units {
		live := s.prog.Objects[u.Source]
		u.pending = u.pending || live != s.built.Objects[u.Source] && live == u.last.file
		u.types = u.first
	}
	s.prog, s.replaced, s.patched = s.built.Clone(), nil, nil
}
