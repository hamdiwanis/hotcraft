package session

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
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
	in           *module
	at           uint64 // the function's address
	name, source string
	old          []*old
	live         *body
	to           uint64  // where its first bytes jump to; its own address before that
	moved        []*body // more copies of the live code, for calls that began in an old one
	next         *body   // what is about to be live
}

// jumps reports whether the code at a function's address leads elsewhere.
func (f *replaced) jumps(at uint64) bool { return f != nil && f.to != at }

// entered reports whether calls that began in old code can be in the live one.
func (f *replaced) entered() bool {
	return slices.ContainsFunc(f.old, func(c *old) bool { return c.way != nil && c.way.to == f.live })
}

// open reports whether Look still looks for calls in an old copy.
func (f *replaced) open(c *old) bool { return !c.done && !c.failed && c.code != f.live.code }

// old is code that nothing calls any more.
type old struct {
	*body
	why    error // it can't go on in the live code, or nil
	since  time.Time
	told   bool // that it still runs
	done   bool // with looking for it
	failed bool // to restart because of it; the next save tries again

	threads []uint64 // that are in it
	first   bool     // it's what one of them was started for
	busy    time.Duration
	can     bool // they may still get to new code
	waits   bool // others are in it, and will get to new code
	missed  int
	unsure  int
	blind   int // looks in a row that saw nobody in it, but not all calls
}

type span struct{ from, to uint64 }

var errLost = errors.New("hcc can't see whether it still runs: the stack of a thread can't be read to its start")
var errSilent = errors.New("hcc can't see whether it still runs: a process that the program forked doesn't answer")

// unseen says why calls may be missing from the stacks.
func unseen(stacks []pause.Stack) error {
	if slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Lost && !t.Silent }) {
		return errLost
	}
	return errSilent
}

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
	Moved   []string  // they went on in their new code
	Waiting []string  // found just now; they will do so
	Running []Running // found just now
	Loops   []string  // these don't return
	Unknown []string  // can't be looked for, because of Why
	Why     error
}

// Running is a function that goes on with its old code.
type Running struct {
	Name string
	Why  error // it can't go on in the new one, or nil
	Can  bool  // but it can if it leaves the loop that it is in
}

// replace records that calls of a function go to new code from now on. known
// means that Look needn't look for the old code.
func (s *Session) replace(r link.Redirect, known bool) {
	f := s.replaced[r.At]
	v := f.next
	for _, o := range append([]*body{f.live}, f.moved...) {
		if o.from = o.at; o.at == r.At {
			if h := s.gates.at[r.At]; h != nil {
				o.from = h.at + h.size()
			} else {
				o.from += s.exe.prog.JumpSize
			}
		}
		f.old = append(f.old, &old{body: o, since: time.Now(), done: known})
	}
	f.old = slices.DeleteFunc(f.old, func(o *old) bool { return o.body == v })
	f.live, f.to, f.moved, f.next = v, cmp.Or(r.To, r.At), nil, nil
	f.name, f.source = r.Name, r.Source
	v.from, v.way = v.at, nil
}

// copy returns the copy of a function that is at an address, or nil.
func (f *replaced) copy(at uint64) *body {
	if f.live.at == at {
		return f.live
	}
	if i := slices.IndexFunc(f.old, func(c *old) bool { return c.at == at }); i >= 0 {
		return f.old[i].body
	}
	return nil
}

// Retry makes Look try once more what a restart couldn't change.
func (s *Session) Retry() {
	for _, f := range s.replaced {
		for _, c := range f.old {
			c.failed = false
		}
	}
}

// main returns the address of the program's main, or 0.
func (s *Session) main() uint64 {
	if k := s.exe.prog.Globals[symbol("main")]; k != nil {
		return k.Addr
	}
	return 0
}

// stays returns why a change can't take effect, if it is in main, which is
// called only once.
func (s *Session) stays(r link.Redirect) error {
	if r.At != s.main() {
		return nil
	}
	f := s.replaced[r.At]
	v := f.current()
	if v.code == f.next.code { // the change was taken back
		return nil
	}
	var stacks []pause.Stack
	var serr error
	for range enough {
		stacks, serr = s.stacks()
		if stacks = ownStacks(stacks); serr != nil || !f.lost(stacks) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	l, err := s.lead(f, v, f.next, stacks)
	if err == nil {
		err = l.stays(v.calls(stacks), true)
	}
	if err == nil && f.lost(stacks) {
		err = unseen(stacks)
	}
	if err == nil {
		return nil
	}
	ended := serr == nil && f.left(stacks)
	if runtime.GOOS == "linux" {
		ended = pause.MainEnded(int(s.Conn.PID))
	}
	if ended { // only other threads are left
		return nil
	}
	return err
}

// needed asks for a restart if main can't get its new code without one.
func (s *Session) needed(r *Result) error {
	if r.Stays == "" || !s.Rebuilds || blocked(r.Why) {
		return nil
	}
	return &link.Restart{Reasons: []string{fmt.Sprintf("%s runs until the program ends, and can't go on in its new code: %v", r.Stays, r.Why)}}
}

// blocked reports whether a function only keeps its old code because of a
// debugger. The next save tries again.
func blocked(why error) bool { return errors.As(why, new(*Debugger)) }

// has reports whether a thread is in one of the copies, or between two.
func (f *replaced) has(at []uint64) bool {
	in := func(v *body) bool { return v.in(at) || v.way != nil && v.way.in(at) }
	return in(f.live) || slices.ContainsFunc(f.moved, in) || slices.ContainsFunc(f.old, func(c *old) bool { return in(c.body) })
}

// lost reports whether a call may run one of the copies where nobody can see it.
func (f *replaced) lost(stacks []pause.Stack) bool {
	return !f.left(stacks) && !slices.ContainsFunc(stacks, func(t pause.Stack) bool { return f.has(t.At) })
}

// left reports whether surely no call runs one of the copies.
func (f *replaced) left(stacks []pause.Stack) bool {
	return !slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Lost || f.has(t.At) })
}

// Look looks for functions that go on with their old code.
func (s *Session) Look() (o Old) {
	if s.Debugged() {
		return o // it may have stopped the program
	}
	if s.basis != nil {
		return o // to lead a loop to new code takes all that Learn finds out
	}
	if len(s.unmoved) > 0 {
		var r Result
		s.moveLoops(&r, s.unmoved)
		o.Moved, s.unmoved = append(o.Moved, r.Moved...), nil
	}
	type copied struct {
		*replaced
		*old
	}
	var open []copied
	for _, f := range s.replaced {
		for _, c := range f.old {
			if f.open(c) && time.Since(c.since) > soon {
				open = append(open, copied{f, c})
			}
			if w := c.way; w != nil && !w.taken && !w.over && s.taken(w) && !slices.Contains(o.Moved, f.name) {
				if f.end(c).code == f.live.code {
					o.Moved = append(o.Moved, f.name)
				}
				s.old.last, s.old.left = append(s.old.last, s.old.left...), nil
			}
		}
	}
	defer func() {
		o.Moved, o.Waiting, o.Loops, o.Unknown = demangle(o.Moved), demangle(o.Waiting), demangle(o.Loops), demangle(o.Unknown)
		for i, r := range o.Running {
			o.Running[i].Name = demangle([]string{r.Name})[0]
		}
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
			now[t] = cmp.Or(pause.Ran(int(s.Conn.PID), t), pause.Ran(int(t), t))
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
		if err == nil {
			s.finish(stacks)
			s.settle()
		}
		for _, t := range stacks {
			if t.Ran != 0 {
				now[t.Thread] = t.Ran
			}
		}
		reached := map[*body]bool{}
		if err == nil {
			for _, f := range s.replaced {
				f.reach(stacks, reached)
			}
		}
		for _, c := range open {
			if err != nil {
				c.done, o.Why = true, err
				if !c.told {
					o.Unknown = append(o.Unknown, c.name)
				}
			} else if c.find(stacks, s.standard, reached[c.body]); (len(c.threads) > 0 || c.unsure >= enough) && !c.told {
				c.told = true
				if c.why == nil && c.way != nil {
					c.why = c.way.plan.Why
				}
				o.Running = append(o.Running, Running{c.name, c.why, c.can && c.way != nil})
			} else if err == nil && c.waits && !c.told {
				c.told, c.done = true, true
				if end := c.end(c.old); end.code == c.live.code {
					o.Waiting = append(o.Waiting, c.name)
				} else if !end.told { // a later save couldn't move that one
					end.told = true
					o.Running = append(o.Running, Running{c.name, end.why, false})
				}
			} else if c.blind >= enough {
				c.done = true
				if !c.told {
					o.Unknown, o.Why = append(o.Unknown, c.name), unseen(stacks)
				}
			}
			newer := slices.Clone(c.replaced.old)
			for _, v := range append([]*body{c.live}, c.moved...) {
				newer = append(newer, &old{body: v, since: time.Now()})
			}
			called := slices.ContainsFunc(newer, func(n *old) bool {
				return n.since.After(c.since) && slices.ContainsFunc(stacks, func(t pause.Stack) bool { return n.in(t.At) })
			})
			// Without -build there is nothing more to do, and new code that runs
			// shows that the save had an effect.
			c.done = c.done || c.told && (!s.Rebuilds || called || c.unsure >= enough || blocked(c.why))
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

// finish frees what is kept for old code, if no thread is in it any more.
func (s *Session) finish(stacks []pause.Stack) {
	s.undescribe(stacks)
	cut := slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Cut })
	lost := slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Lost })
	for _, f := range s.replaced {
		reached := map[*body]bool{}
		for _, c := range f.old { // a way leads to a later one
			w := c.way
			runs := reached[c.body] || slices.ContainsFunc(stacks, func(t pause.Stack) bool {
				return c.in(t.At) || c.in(t.Maybe) || w != nil && (w.in(t.At) || w.in(t.Maybe))
			})
			switch {
			case c.gone:
			case !runs && c.at != f.at && time.Since(c.since) > soon && (!cut || !lost && c.missed >= enough) && (w == nil || w.taken || w.over):
				c.done = true
				c.drop()
				if f.in != nil {
					f.in.prog.Done(c.at)
				}
			case w != nil:
				reached[w.to] = true
			}
		}
	}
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
					c.find(stacks, s.standard, false)
					left = left || !c.done && !c.waits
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

// end returns the last copy that the calls in an old one get to.
func (f *replaced) end(c *old) *old {
	for c.way != nil {
		i := slices.IndexFunc(f.old, func(o *old) bool { return o.body == c.way.to })
		if i < 0 {
			return &old{body: c.way.to} // it isn't old
		}
		c = f.old[i]
	}
	return c
}

// reach adds the copies that calls in older ones can still get to.
func (f *replaced) reach(stacks []pause.Stack, reached map[*body]bool) {
	for _, c := range f.old { // a way leads to a later one
		if c.way != nil && (reached[c.body] || slices.ContainsFunc(stacks, func(t pause.Stack) bool {
			return c.in(t.At) || c.in(t.Maybe) || c.way.in(t.At) || c.way.in(t.Maybe)
		})) {
			reached[c.way.to] = true
		}
	}
}

// find looks for old code on the threads' stacks. reached means that calls in
// even older code can get there.
func (c *old) find(stacks []pause.Stack, standard func(pc uint64) bool, reached bool) {
	c.threads, c.first, c.can, c.waits = nil, false, true, false
	maybe, sure, lost := false, true, false
	for _, t := range stacks {
		sure, lost = sure && !t.Cut, lost || t.Lost
		i := c.last(t.At)
		can, will := c.leaves(t.At)
		if i >= 0 && will {
			c.waits = true
		} else if i >= 0 {
			c.can = c.can && can
			c.threads = append(c.threads, t.Thread)
			c.first = c.first || !t.Cut && !t.Fork && !slices.ContainsFunc(t.At[i+1:], func(pc uint64) bool { return !standard(pc) })
		}
		maybe = maybe || c.in(t.Maybe)
	}
	blind := c.blind
	c.blind = 0
	switch {
	case len(c.threads) > 0:
		c.missed, c.unsure = 0, 0
	case c.waits:
		c.missed, c.unsure = 0, 0
	case maybe:
		c.missed = 0
		c.unsure++
	case reached:
		c.missed, c.unsure = 0, 0
	default:
		c.unsure = 0
		c.missed++
		c.done = sure || !lost && c.missed >= enough
		if lost {
			c.blind = blind + 1
		}
		if c.way != nil {
			c.way.over = c.done
		}
	}
}

// leaves reports whether all calls of a thread in the old code can get to new
// code, and whether they are certain to.
func (c *old) leaves(at []uint64) (can, will bool) {
	can, will = c.way != nil, c.way != nil
	for _, pc := range at {
		if can && c.in([]uint64{pc}) {
			is, sure := c.way.edit.Reaches(c.way.plan, int(pc-c.at))
			can, will = is, will && sure
		}
	}
	return can, will && can
}

// ownStacks leaves out the forks. In a server, each one leaves main's loop.
func ownStacks(stacks []pause.Stack) []pause.Stack {
	return slices.DeleteFunc(slices.Clone(stacks), func(t pause.Stack) bool { return t.Fork })
}

// stacks returns those of the program and of its forks.
func (s *Session) stacks() (out []pause.Stack, err error) {
	if s.pauser == nil || s.fallback != "" {
		out, err = s.Conn.Stacks(s.text(), s.frames)
	} else {
		out, err = s.pauser.Stacks(s.text())
	}
	// One that waits after a crash is in a signal handler, maybe on another stack.
	for c := range s.stopped {
		t := pause.Stack{Cut: c.raw.Middle == nil, PID: int(s.Conn.PID)}
		for _, f := range c.raw.Frames {
			t.At, t.SP = append(t.At, f.PC), append(t.SP, f.SP)
		}
		t.At = slices.Insert(t.At, c.raw.Inner, c.raw.Middle...)
		t.SP = slices.Insert(t.SP, c.raw.Inner, make([]uint64, len(c.raw.Middle))...)
		out = append(out, t)
	}
	out = append(out, s.Conn.Forks.Stacks(s.text(), s.frames)...)
	if s.hides() != "" {
		for i := range out {
			out[i].Cut, out[i].Lost = true, true
		}
	}
	return out, err
}

// hides says why calls may be missing from every stack, or "".
func (s *Session) hides() string {
	if s.chained {
		for _, u := range s.units {
			if u.frameless() {
				return filepath.Base(u.Source) + " is built with -fomit-frame-pointer"
			}
		}
	}
	return ""
}

// frameless reports whether the callers of its functions can't be found by
// frame pointers.
func (u *unit) frameless() bool { return slices.Contains(u.Args, "-fomit-frame-pointer") }

// standard reports whether an address is in the C++ standard library, such as
// the part of std::thread that is compiled into the program.
func (s *Session) standard(pc uint64) bool {
	if !slices.ContainsFunc(s.text(), func(t [2]uint64) bool { return pc > t[0] && pc <= t[1] }) {
		return true // on macOS, stacks have the system's libraries too
	}
	for _, m := range s.modules() {
		for n, k := range m.prog.Globals {
			if pc > k.Addr && pc <= k.Addr+k.Size {
				n = strings.TrimLeft(n, "_")
				return strings.HasPrefix(n, "ZNSt") || strings.HasPrefix(n, "ZNKSt") || strings.HasPrefix(n, "ZSt")
			}
		}
	}
	return false
}
