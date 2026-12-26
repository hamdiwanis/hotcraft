package session

import (
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/link"
)

// guard says whether the static variable of a function is set up, and whether
// a thread may be doing that.
func (s *Session) guard(m *module, k *link.Known) (done, busy bool) {
	if k == nil {
		return false, true
	}
	at := k.Addr
	if k.Bind != "" {
		var err error
		if at, err = s.boundTo(m, k.Bind, at); err != nil {
			return false, true
		}
	}
	b, err := s.Conn.Read(at, 8)
	if err != nil {
		return false, true
	}
	done = b[0] == 1
	return done, !done && slices.ContainsFunc(b, func(b byte) bool { return b != 0 })
}
