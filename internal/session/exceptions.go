package session

import (
	"fmt"
	"regexp"
	"slices"
	"syscall"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// throwers catch an exception themselves if nobody else does, and end the
// program.
var throwers = regexp.MustCompile(`^(__cxa_(re)?throw$|__cxa_call_terminate$|_ZSt17rethrow_exception|_Unwind_Resume)`)

// catches counts the catches that never end if the innermost calls up to i are
// given up. To the program, the exceptions would stay the current ones.
func (s *Session) catches(c *Crash, i int) (int, error) {
	unsure := fmt.Errorf("hcc can't tell which exceptions %s was handling", demangle([]string{c.calls[i].fn.name})[0])
	given, stay := c.split(i)
	own, in := 0, false // begun by a thrower
	again := 0          // what Apple's handler of std::terminate throws and catches once more
	for j, f := range c.calls[:i+1] {
		switch {
		case f.fn != nil:
			in = false
		case f.Name == "_ZL15_objc_terminatev":
			again++
		case !in && throwers.MatchString(f.Name):
			if in = true; c.raw.Signal != syscall.SIGABRT && !slices.ContainsFunc(c.calls[:j], func(f call) bool { return f.fn != nil }) {
				return 0, unsure // it didn't get that far
			}
			own++
		}
	}
	catching, resuming := false, false
	for _, f := range given {
		switch {
		case bare(f.name) == "__clang_call_terminate":
			own++
		case f.uses("__cxa_begin_catch"):
			catching = true
		case f.uses("_Unwind_Resume"):
			resuming = true
		}
	}
	if own+again == 0 && !catching && !(resuming && c.raw.Thrown > 0) {
		return 0, nil
	}
	all, ok := s.caught(c.raw)
	if all > 0 {
		own += again
	}
	switch {
	case !ok || own > all || c.raw.Thrown > 0:
		return 0, unsure
	case own == all || !catching:
		return own, nil
	case slices.ContainsFunc(stay, func(f *function) bool {
		return f == nil || f.atom == nil || f.in.prog.Optimised[f.source] || f.atom.Fitted || f.uses("__cxa_begin_catch")
	}):
		return 0, unsure
	}
	return all, nil
}

// split returns the functions that are given up with the innermost calls up to
// i, and those that stay. What calls main or starts a thread doesn't count.
func (c *Crash) split(i int) (given, stay []*function) {
	for _, f := range c.calls[:i+1] {
		if f.fn != nil {
			given = append(given, f.fn)
		}
	}
	for _, f := range c.calls[i+1:] {
		if stay = append(stay, f.fn); f.fn != nil && bare(f.fn.name) == "main" {
			break
		}
	}
	for len(stay) > 0 && stay[len(stay)-1] == nil {
		stay = stay[:len(stay)-1]
	}
	if i >= c.raw.Inner {
		return append(given, c.middle...), stay
	}
	if c.raw.Middle == nil {
		stay = append(stay, nil) // too many to know
	}
	return given, append(stay, c.middle...)
}

func (f *function) uses(name string) bool {
	return slices.ContainsFunc(f.atom.Relocs, func(r obj.Reloc) bool { return bare(r.Sym.Name) == name })
}

// caught counts the catches that a thread is in. The C++ ABI says how the
// libraries keep them, but not what they have in front of that.
func (s *Session) caught(c *agent.Crash) (n int, ok bool) {
	if c.Thrown < 0 {
		return 0, false
	}
	at := c.Caught
	for seen := 0; at != 0; seen++ {
		b, err := s.Conn.Read(at, 104)
		if err != nil || seen > 1000 || n > 1<<16 {
			return 0, false
		}
		next := 32
		switch {
		case le.Uint64(b[80:])>>8 == 0x474e5543432b2b: // GNUCC++
		case le.Uint64(b[96:])>>8 == 0x434c4e47432b2b: // CLNGC++
			next = 48
		default:
			return 0, false
		}
		times := int(int32(le.Uint32(b[next+8:])))
		n += max(times, -times)
		at = le.Uint64(b[next:])
	}
	return n, true
}
