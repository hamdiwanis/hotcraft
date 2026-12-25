package session

import (
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// A call that began before its function was replaced goes on with the old
// code. Most calls end soon. A program's main loop doesn't.

// LookEvery is how often Look should be called.
const LookEvery = 250 * time.Millisecond

const (
	soon    = time.Second     // most calls have ended by then
	forLong = 3 * time.Second // a call that is at work for so much longer is a loop
	enough  = 3               // looks that settle it if one alone may be wrong
)

// replaced is a function with old copies. A thread may still be in one.
type replaced struct {
	name, source string
	old          []*old
	live         span
	to           uint64 // where its first bytes jump to
	code         string // the fingerprint of what is live
}

// old is code that nothing calls any more.
type old struct {
	span
	code   string
	since  time.Time
	told   bool // that it still runs
	done   bool // with looking for it
	failed bool // to restart because of it; the next save tries again

	threads []uint64 // that are in it
	first   bool     // it's what one of them was started for
	busy    time.Duration
	missed  int
	unsure  int
}

type span struct{ from, to uint64 }

// in reports whether a thread is in this code, which it gets to only from its
// start.
func (s span) in(at []uint64) bool { return s.last(at) >= 0 }

func (s span) last(at []uint64) int {
	for i := len(at) - 1; i >= 0; i-- {
		if at[i] > s.from && at[i] <= s.to {
			return i
		}
	}
	return -1
}

// looks is what Look remembers.
type looks struct {
	at    time.Time
	ran   map[uint64]uint64 // the CPU time of threads
	woken bool              // the threads ran because of the last look
	blind int               // looks in a row that failed
}

// Old says which functions go on with their old code after a save.
type Old struct {
	Running []string // found just now
	Loops   []string // these don't return
	Unknown []string // can't be looked for, because of Why
	Why     error
}

// replace records that calls of a function go to new code from now on. known
// means that Look needn't look for the old code.
func (s *Session) replace(r link.Redirect, known bool) {
	if s.replaced == nil {
		s.replaced = map[uint64]*replaced{}
	}
	f := s.replaced[r.At]
	if f == nil {
		f = &replaced{name: r.Name, source: r.Source, live: span{r.At + s.prog.JumpSize, r.At + r.Size}, code: r.Was}
		s.replaced[r.At] = f
	}
	f.old = append(f.old, &old{span: f.live, code: f.code, since: time.Now(), done: known})
	f.live, f.to, f.code = span{r.Body, r.Body + r.ToSize}, r.To, r.Is
}

// retry makes Look try once more what a restart couldn't change.
func (s *Session) retry() {
	for _, f := range s.replaced {
		for _, c := range f.old {
			c.failed = false
		}
	}
}

// main returns the address of the program's main, or 0.
func (s *Session) main() uint64 {
	if k := s.prog.Globals[symbol("main")]; k != nil {
		return k.Addr
	}
	return 0
}

// stays reports whether a change can't take effect because it is in main, which
// is called only once.
func (s *Session) stays(r link.Redirect) bool {
	if r.At != s.main() {
		return false
	}
	if f := s.replaced[r.At]; f != nil && len(f.old) > 0 && f.old[0].code == r.Is {
		return false // the change was taken back
	}
	return !s.mainEnded(span{r.At, r.At + r.Size})
}

// mainEnded reports whether only other threads are left.
func (s *Session) mainEnded(main span) bool {
	if runtime.GOOS == "linux" {
		return pause.MainEnded(int(s.Conn.PID))
	}
	stacks, err := s.stacks()
	return err == nil && !slices.ContainsFunc(stacks, func(t pause.Stack) bool { return main.in(t.At) })
}

// Look looks for functions that go on with their old code.
func (s *Session) Look() (o Old) {
	type copied struct {
		*replaced
		*old
	}
	var open []copied
	for _, f := range s.replaced {
		for _, c := range f.old {
			if !c.done && !c.failed && c.code != f.code && time.Since(c.since) > soon {
				open = append(open, copied{f, c})
			}
		}
	}
	defer func() {
		o.Running, o.Loops, o.Unknown = demangle(o.Running), demangle(o.Loops), demangle(o.Unknown)
	}()
	passed := min(time.Since(s.looks.at), 2*LookEvery)
	if len(open) == 0 {
		s.looks = looks{}
		return o
	}
	was, now := s.looks.ran, map[uint64]uint64{}
	worked := func(t uint64) bool {
		before, ok := was[t]
		return ok && (now[t] != before || before == 0) // 0: the system doesn't say
	}
	still := true
	for _, c := range open {
		for _, t := range c.threads {
			now[t] = pause.Ran(int(s.Conn.PID), t)
			still = still && !worked(t)
		}
		still = still && c.threads != nil
	}
	s.looks.ran = now
	if s.looks.woken {
		s.looks.woken = false
		return o
	}
	s.looks.at = time.Now()
	if !still || runtime.GOOS == "darwin" {
		stacks, err := s.stacks()
		if s.looks.blind++; err != nil && s.looks.blind < enough {
			return o
		}
		s.looks.blind, s.looks.woken = 0, runtime.GOOS == "linux"
		for _, t := range stacks {
			if t.Ran != 0 {
				now[t.Thread] = t.Ran
			}
		}
		for _, c := range open {
			if err != nil {
				c.done, o.Why = true, err
				if !c.told {
					o.Unknown = append(o.Unknown, c.name)
				}
			} else if c.find(stacks, s.standard); (len(c.threads) > 0 || c.unsure >= enough) && !c.told {
				c.told = true
				o.Running = append(o.Running, c.name)
			}
			newer := append(slices.Clone(c.replaced.old), &old{span: c.live, since: time.Now()})
			called := slices.ContainsFunc(newer, func(n *old) bool {
				return n.since.After(c.since) && slices.ContainsFunc(stacks, func(t pause.Stack) bool { return n.in(t.At) })
			})
			// Without -build there is nothing more to do, and new code that runs
			// shows that the save had an effect.
			c.done = c.done || c.told && (!s.Rebuilds || called || c.unsure >= enough)
		}
	}
	for _, c := range open {
		// Waiting for input, for example, isn't a loop: the call may end with
		// it. But nothing calls the function that a thread was started for.
		if c.first || slices.ContainsFunc(c.threads, worked) {
			c.busy += passed
		}
		if !c.done && c.busy >= forLong {
			c.busy, c.failed = 0, true
			o.Loops = append(o.Loops, c.name)
		}
	}
	return o
}

// Returned reports whether the calls that made a restart necessary have ended
// after all.
func (s *Session) Returned() bool {
	for range enough {
		stacks, err := s.stacks()
		if err != nil {
			return false
		}
		left := false
		for _, f := range s.replaced {
			for _, c := range f.old {
				if c.failed && !c.done {
					c.find(stacks, s.standard)
					left = left || !c.done
				}
			}
		}
		if !left {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// find looks for old code on the threads' stacks.
func (c *old) find(stacks []pause.Stack, standard func(pc uint64) bool) {
	c.threads, c.first = nil, false
	maybe, sure := false, true
	for _, t := range stacks {
		sure = sure && !t.Cut
		if i := c.last(t.At); i >= 0 {
			c.threads = append(c.threads, t.Thread)
			c.first = c.first || !t.Cut && !slices.ContainsFunc(t.At[i+1:], func(pc uint64) bool { return !standard(pc) })
		}
		maybe = maybe || c.in(t.Maybe)
	}
	switch {
	case len(c.threads) > 0:
		c.missed, c.unsure = 0, 0
	case maybe:
		c.missed = 0
		c.unsure++
	default:
		c.unsure = 0
		c.missed++
		c.done = sure || c.missed >= enough
	}
}

func (s *Session) stacks() (out []pause.Stack, err error) {
	if s.pauser == nil || s.fallback != "" {
		out, err = s.Conn.Stacks()
	} else {
		out, err = s.pauser.Stacks(s.Conn.Pool)
	}
	// One that waits after a crash is in a signal handler, maybe on another stack.
	for c := range s.stopped {
		t := pause.Stack{Cut: c.raw.Middle == nil}
		for _, f := range c.raw.Frames {
			t.At = append(t.At, f.PC)
		}
		t.At = slices.Insert(t.At, c.raw.Inner, c.raw.Middle...)
		out = append(out, t)
	}
	return out, err
}

// standard reports whether an address is in the C++ standard library, such as
// the part of std::thread that is compiled into the program.
func (s *Session) standard(pc uint64) bool {
	for n, k := range s.prog.Globals {
		if pc > k.Addr && pc <= k.Addr+k.Size {
			n = strings.TrimLeft(n, "_")
			return strings.HasPrefix(n, "ZNSt") || strings.HasPrefix(n, "ZNKSt") || strings.HasPrefix(n, "ZSt")
		}
	}
	return false
}
