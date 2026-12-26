package session

import (
	"fmt"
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

// unset names the variables that would never get a value, because only the old
// code sets them up and it hasn't done so.
func (s *Session) unset(mods []*module, patches []*link.Patch) (reasons []string) {
	for i, p := range patches {
		for _, v := range p.Unset {
			if done, _ := s.guard(mods[i], v.Guard); !done {
				reasons = append(reasons, fmt.Sprintf("the initial value of %s is a constant now, and the program hasn't set it up yet", v.Name))
			}
		}
	}
	return reasons
}
