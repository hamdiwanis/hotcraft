package session

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// leavesBehind refuses if something would go on using the old memory of a
// variable that gets new memory. Before the hooks ran, only what they can't
// change counts: pointers that running functions have.
func (s *Session) leavesBehind(patches []*link.Patch, hooked bool) error {
	var old []link.Moved
	var names []string
	for _, p := range patches {
		for _, m := range p.Behind {
			old, names = append(old, m), append(names, m.Name)
		}
	}
	if len(old) == 0 {
		return nil
	}
	const passing = 100 * time.Millisecond // for calls in other threads
	for end := time.Now().Add(passing); ; time.Sleep(5 * time.Millisecond) {
		uses, err := s.uses(old)
		if errors.Is(err, agent.ErrGone) || errors.Is(err, agent.ErrClosed) {
			return err
		} else if err != nil {
			return &link.Restart{Reasons: demangle([]string{fmt.Sprintf("%s would get new memory, and hcc can't tell what has a pointer to it: %s", strings.Join(names, ", "), strings.TrimPrefix(err.Error(), "agent: "))})}
		}
		var reasons []string
		for _, u := range uses {
			who := "the program has stored"
			switch {
			case u.done || !u.runs && !hooked:
				continue
			case u.in != "":
				who = u.in + " still has"
			case u.Func != "":
				who = u.Func + " is running and has"
			case u.runs:
				who = "a running function may have"
			}
			reasons = append(reasons, who+" a pointer to "+u.What+", which would get new memory")
		}
		if len(reasons) == 0 {
			return nil
		} else if time.Now().After(end) {
			slices.Sort(reasons)
			return &link.Restart{Reasons: demangle(slices.Compact(reasons))}
		}
	}
}

// unwinds reports whether a place belongs to Apple's list of the code that hcc
// has registered for exceptions: a description, where the code begins and ends,
// and the description again.
func (s *Session) unwinds(in *agent.Conn, at uint64) bool {
	b, err := in.Read(at-16, 40)
	if err != nil || runtime.GOOS != "darwin" {
		return false
	}
	word := func(i int) uint64 { return binary.LittleEndian.Uint64(b[8*i:]) }
	list := func(i int) bool {
		return word(i) == word(i+3) && s.placed(word(i)) && word(i+1) < word(i+2) && s.placed(word(i+1)) && s.placed(word(i+2)-1)
	}
	return list(0) || list(1)
}

// atExit reports whether a place belongs to what the C library calls at exit:
// a destructor, its object, and the program or library that both are in. The
// destructor leaves objects alone that were left behind.
func (s *Session) atExit(in *agent.Conn, at uint64) bool {
	b, err := in.Read(at+8, 8)
	return err == nil && slices.ContainsFunc(s.modules(), func(m *module) bool {
		h := m.prog.DSOHandle()
		return h != 0 && h == binary.LittleEndian.Uint64(b)
	})
}
