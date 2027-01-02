package session

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/move"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// olds are the old copies of constants that moved.
type olds struct {
	all  []link.Moved
	last []string     // the names of those that StillUsing has to look for
	left []string     // of those that calls in old code use
	vars []link.Moved // what variables had before they got new memory
}

func (o *olds) add(patches []*link.Patch) {
	for _, m := range moved(patches) {
		o.all, o.last = append(o.all, m), append(o.last, m.Name)
	}
	for _, p := range patches {
		o.vars = append(o.vars, p.Behind...)
	}
}

func (o *olds) of(names []string) (out []link.Moved) {
	for _, m := range o.all {
		if slices.Contains(names, m.Name) {
			out = append(out, m)
		}
	}
	return out
}

func moved(patches []*link.Patch) (out []link.Moved) {
	for _, p := range patches {
		out = append(out, p.Moved...)
	}
	return out
}

// Use is something that has a pointer to the old copy of a constant.
type Use struct {
	Func string // whose call has it, if one does
	What string // the constant
	Ends bool   // it gets the new copy when it is called again
	in   string // the variable that has it, if that is known
	from uint64 // where it is, or 0 in a register
	old  bool   // the call is of a function that was replaced, which Look tells
	runs bool   // on a stack, or in a register
	done bool   // the call doesn't use it anymore, or only a library that it went to has it
}

// process is where to look for pointers: the program, or a fork of it.
type process struct {
	*agent.Conn
	threads func() ([]pause.Thread, error)
}

// eachFork looks for pointers in all forks that answer.
func (s *Session) eachFork(old []link.Moved, do func(c *agent.Conn, uses []Use, err error)) {
	type fork struct {
		*agent.Conn
		found [][2]uint64
		err   error
		done  chan struct{}
	}
	ready, over := make(chan fork), make(chan struct{})
	go func() {
		defer close(over)
		s.Conn.Forks.Each(func(c *agent.Conn) {
			found, err := c.Pointers(ranges(old))
			f := fork{c, found, err, make(chan struct{})}
			select {
			case ready <- f:
				<-f.done
			case <-over:
			}
		})
	}()
	for {
		select {
		case f := <-ready:
			var uses []Use
			if f.err == nil {
				uses, f.err = s.among(process{f.Conn, func() ([]pause.Thread, error) { return s.Conn.Forks.Threads(f.Conn) }}, old, f.found)
			}
			do(f.Conn, uses, f.err)
			close(f.done)
		case <-over:
			return
		}
	}
}

// moving returns the old copies of the constants that patches move.
func (s *Session) moving(patches []*link.Patch) (names []string, old []link.Moved) {
	moved := moved(patches)
	for _, m := range moved {
		names = append(names, m.Name)
	}
	return names, append(s.old.of(names), moved...)
}

// holders returns the reasons why constants can't move: something would use
// the old copy for good. stays means that the result says so about main.
func (s *Session) holders(patches []*link.Patch, stays bool) (reasons []string, err error) {
	names, old := s.moving(patches)
	if len(names) == 0 {
		return nil, nil
	}
	uses, err := s.uses(old)
	return holding(names, uses, err, stays)
}

// inForks returns for each fork why constants can't move there.
func (s *Session) inForks(patches []*link.Patch, stays bool) map[*agent.Conn]string {
	names, old := s.moving(patches)
	if len(names) == 0 {
		return nil
	}
	out := map[*agent.Conn]string{}
	s.eachFork(old, func(c *agent.Conn, uses []Use, err error) {
		why, err := holding(names, uses, err, stays)
		if err != nil {
			why = []string{err.Error()} // it has ended
		}
		out[c] = strings.Join(demangle(why), ", ")
	})
	return out
}

func holding(names []string, uses []Use, err error, stays bool) (reasons []string, _ error) {
	if errors.Is(err, agent.ErrGone) {
		return nil, err
	} else if err != nil {
		return []string{fmt.Sprintf("%s changed, and hcc can't tell what has a pointer to it: %s", strings.Join(names, ", "), strings.TrimPrefix(err.Error(), "agent: "))}, nil
	}
	for _, u := range uses {
		switch {
		case u.Ends || stays && u.Func == symbol("main"):
			continue
		case u.in != "":
			reasons = append(reasons, u.in+" points to "+u.What+", which changed")
		case u.Func != "":
			reasons = append(reasons, u.Func+" keeps a pointer to "+u.What+", which changed")
		default:
			reasons = append(reasons, "the program has stored a pointer to "+u.What+", which changed")
		}
	}
	slices.Sort(reasons)
	return slices.Compact(reasons), nil
}

// StillUsing returns what goes on using old copies of constants that moved
// since the last time. It reports false if that isn't known yet.
func (s *Session) StillUsing() (out []Use, known bool) {
	if len(s.old.last) == 0 {
		return nil, true
	}
	old := s.old.of(s.old.last)
	out, err := s.uses(old)
	if err != nil {
		return nil, false
	}
	s.eachFork(old, func(_ *agent.Conn, uses []Use, _ error) { out = append(out, uses...) })
	s.old.last, s.old.left = nil, nil
	out = slices.DeleteFunc(out, func(u Use) bool {
		if u.old {
			s.old.left = append(s.old.left, u.What)
		}
		return u.old
	})
	for i := range out {
		out[i].Func, out[i].What = demangle([]string{out[i].Func})[0], demangle([]string{out[i].What})[0]
	}
	return out, true
}

func ranges(old []link.Moved) (out [][2]uint64) {
	for _, m := range old {
		out = append(out, [2]uint64{m.From, m.To})
	}
	return out
}

// uses finds what in the program has a pointer into the old copies.
func (s *Session) uses(old []link.Moved) ([]Use, error) {
	found, err := s.Conn.Pointers(ranges(old))
	if err != nil {
		return nil, err
	}
	return s.among(process{s.Conn, s.threads}, old, found)
}

// among tells what has the pointers that were found in a process, and looks at
// its threads. If one is where its calls can't be told, it looks again.
func (s *Session) among(in process, old []link.Moved, found [][2]uint64) (out []Use, err error) {
	what := func(p uint64) string {
		return old[slices.IndexFunc(old, func(m link.Moved) bool { return p >= m.From && p < m.To })].Name
	}
	var places [][2]uint64
	for _, f := range found {
		name, known := "", false
		for _, m := range s.modules() {
			if !known {
				name, known = m.prog.Variable(f[0])
			}
		}
		has := func(m link.Moved) bool { return f[0] >= m.From && f[0] < m.To }
		if !known && (slices.ContainsFunc(s.old.vars, has) || s.placed(f[0]) || s.describes(f[0]) || s.unwinds(in.Conn, f[0]) || s.atExit(in.Conn, f[0])) {
			continue
		} else if known {
			out = append(out, Use{What: what(f[1]), in: name, from: f[0]})
		} else {
			places = append(places, f)
		}
	}
	code := program{s: s, in: in.Conn}
	if runtime.GOOS == "linux" {
		mem, err := os.Open(pause.Proc(int(in.PID), "mem"))
		if err != nil {
			return nil, err
		}
		defer mem.Close()
		code.mem = mem
	}
	code.copies = s.copies()
	const patience = 2 * time.Second
	begin := time.Now()
	var told []held // what the latest look found that could tell whose the pointers are
	for n := 1; ; {
		more, err := s.calling(in, ranges(old), places, code)
		for i := range more {
			more[i].What = what(more[i].at)
		}
		stays := func(u held) bool { return !u.Ends && !u.done }
		unknown := slices.ContainsFunc(more, func(u held) bool { return stays(u) && u.Func == "" })
		if err == nil && !unknown {
			told = more
		}
		if n == 5 || err == nil && !slices.ContainsFunc(more, stays) {
			if err == nil && told != nil {
				more = told
			}
			for _, u := range more {
				out = append(out, u.Use)
			}
			return out, err
		}
		starved := pause.Starved(int(in.PID))
		time.Sleep(10 * time.Millisecond)
		if !unknown || !starved() || time.Since(begin) > patience {
			n++
		}
	}
}

type held struct {
	Use
	at uint64
}

// calling finds the calls that have a pointer into the pieces of memory. places
// are those pointers that aren't in the main thread's stack.
func (s *Session) calling(is process, into, places [][2]uint64, code program) (out []held, err error) {
	threads, err := is.threads()
	if err != nil {
		return nil, err
	}
	for _, f := range places {
		if !slices.ContainsFunc(threads, func(t pause.Thread) bool { return t.Has(f[0], code) }) {
			out = append(out, held{at: f[1], Use: Use{from: f[0]}})
		}
	}
	fns := pause.Functions{Plain: code.plain, Other: code.other, Mem: code, Main: code.main}
	in := func(c pause.Call) uint64 { return c.PC[len(c.PC)-1] - 1 }
	for _, t := range threads {
		found := t.Pointers(into)
		if len(found) == 0 {
			continue
		}
		calls, ok := t.Calls(fns)
		kept, all := t.Kept(int(is.PID), s.frames)
		if calls = pause.Real(calls, kept); !ok || fns.Missing(calls, kept) {
			calls, ok = nil, false
			if all {
				calls, ok = t.Known(fns, kept)
			}
		}
		top := ^uint64(0) // from there on, the stack has the thread's own data
		if all && len(kept) > 0 {
			top = slices.Max(slices.Collect(maps.Keys(kept)))
		}
		for i := range calls {
			calls[i] = code.settle(calls[i])
		}
		for _, f := range found {
			if f[0] != 0 && is.CrashedAt(f[0]) {
				continue // the thread goes on with other registers
			}
			i := slices.IndexFunc(calls, func(c pause.Call) bool { return f[0] < c.To })
			if !ok || i < 0 {
				above := ok && len(calls) > 0 && code.above(calls[len(calls)-1], f[0]) && f[0] < arguments(int(is.PID))
				u := held{at: f[1], Use: Use{runs: true, Ends: above, done: above}}
				if ok && !above && f[0] >= top {
					u.Use = Use{from: f[0]}
				}
				out = append(out, u)
				continue
			}
			brief := f[0] < calls[i].From || slices.Contains(kept[calls[i].To].Slots, f[0])
			for n := len(calls) - 1; n >= i && brief; n-- {
				k, known := kept[calls[n].To]
				if (known && slices.Contains(k.Values, f[1]) || !known && fns.Registers(in(calls[n]))) && code.keeps(calls[n]) {
					i, brief = n, false
				}
			}
			c := code.find(in(calls[i]))
			u := held{at: f[1], Use: Use{Func: c.name, old: c.old, runs: true}}
			if brief {
				u.done = f[0] != 0 || t.PC != calls[0].PC[0]
			} else if f[0] != 0 {
				u.done = !code.needs(calls[i], f[0])
			}
			// Nothing calls main again, nor what a thread was started for.
			first := !slices.ContainsFunc(calls[i+1:], func(c pause.Call) bool { return !s.standard(in(c)) })
			u.Ends = brief || !first && u.Func != symbol("main")
			out = append(out, u)
		}
	}
	return out, nil
}

// arguments returns where the program's arguments and environment begin, above
// the main stack. The program can change those.
func arguments(pid int) uint64 {
	if runtime.GOOS != "linux" {
		return ^uint64(0)
	}
	b, _ := os.ReadFile(pause.Proc(pid, "stat"))
	stat := strings.Fields(string(b[bytes.LastIndexByte(b, ')')+1:]))
	const startStack = 28 - 3
	if len(stat) <= startStack {
		return 0
	}
	at, _ := strconv.ParseUint(stat[startStack], 10, 64)
	return at
}

// threads copies what the program's threads have on their stacks.
func (s *Session) threads() ([]pause.Thread, error) {
	if s.pauser != nil && s.fallback == "" {
		if out, err := s.pauser.Threads(); !errors.Is(err, pause.ErrUnavailable) {
			return out, err
		}
	}
	return s.Conn.Threads()
}

// program is the program's code and memory.
type program struct {
	s      *Session
	in     *agent.Conn
	copies []copied
	mem    io.ReaderAt // nil on macOS
}

// copied is one copy of a function that hcc has a source for.
type copied struct {
	span
	at    uint64
	name  string
	plain bool // built without optimising, with a frame pointer
	old   bool // it isn't what a call runs now
	body  func() *body
}

// code describes the function that a call is in, and where, if that is certain.
func (p program) code(call pause.Call) (fn *move.Func, at int) {
	if len(call.PC) > 1 {
		return nil, 0
	}
	c := p.find(call.PC[0] - 1)
	v := c.body()
	fn, err := v.run()
	if like, lerr := v.like(); err != nil || lerr != nil || like.Reenters() {
		return nil, 0
	}
	return fn, int(call.PC[0] - c.at)
}

// above reports whether a place is above main, where what ran before it left
// what nobody uses.
func (p program) above(call pause.Call, place uint64) bool {
	fn, _ := p.code(call)
	return fn != nil && p.main(call.PC[0]-1) && fn.Above(place, call.FP)
}

// needs reports whether a call may still use a pointer at a place in its frame.
func (p program) needs(call pause.Call, place uint64) bool {
	fn, at := p.code(call)
	return fn == nil || fn.Needs(at, place, call.FP)
}

// keeps reports whether a call may have a pointer in a register while it calls
// something else.
func (p program) keeps(call pause.Call) bool {
	fn, at := p.code(call)
	return fn == nil || fn.Keeps(at)
}

// settle finds out which return address is a call's own, if there are several.
func (p program) settle(call pause.Call) pause.Call {
	own := call
	for n, at := range call.At {
		if len(call.At) < 2 {
			break
		}
		c := p.find(call.PC[n] - 1)
		if fn, err := c.body().run(); err != nil {
			return call
		} else if fn.Called(int(call.PC[n]-c.at), at, call.FP) {
			if len(own.PC) == 1 {
				return call
			}
			own.PC, own.From = call.PC[n:n+1], at
		}
	}
	return own
}

func (p program) find(pc uint64) *copied {
	n, _ := slices.BinarySearchFunc(p.copies, pc, func(c copied, pc uint64) int {
		if c.from <= pc {
			return -1
		}
		return 1
	})
	if n == 0 || pc > p.copies[n-1].to {
		return nil
	}
	return &p.copies[n-1]
}

func (p program) plain(pc uint64) uint64 {
	if c := p.find(pc); c != nil && c.plain {
		return c.at
	}
	return 0
}

func (p program) main(pc uint64) bool {
	c := p.find(pc)
	return c != nil && c.name == symbol("main")
}

// other reports whether an address is in any other code of the program and of
// the libraries that hcc patches, apart from what calls main.
func (p program) other(pc uint64) bool {
	s := p.s
	if p.plain(pc) != 0 {
		return false
	}
	if s.added(pc) || s.gates.has(pc) {
		return true
	}
	return slices.ContainsFunc(s.modules(), func(m *module) bool {
		at := pc - m.at.Slide
		return m.im.Code(at, 1) != nil && (m != s.exe || m.im.Entry == 0 || at < m.im.Entry || at > m.im.Entry+64)
	})
}

// ReadAt gives the code of functions as it was before they were replaced.
func (p program) ReadAt(b []byte, at int64) (n int, err error) {
	if p.mem != nil {
		n, err = p.mem.ReadAt(b, at)
	} else if got, e := p.in.Read(uint64(at), uint64(len(b))); e == nil {
		n = copy(b, got)
	} else {
		err = e
	}
	if g := p.s.gates.at[uint64(at)]; g != nil && g.set && g.at-uint64(at) < uint64(n) {
		copy(b[g.at-uint64(at):n], g.was)
	}
	return n, err
}

// copies lists all copies of the program's functions that hcc has a source for.
func (s *Session) copies() (out []copied) {
	frames := func(p *part) bool { return p != nil && !p.unit.frameless() }
	for _, f := range s.replaced {
		add := func(v *body, old bool) {
			out = append(out, copied{v.span, v.at, f.name, !v.optimised && frames(v.of), old, func() *body { return v }})
		}
		for _, v := range append(slices.Clone(f.moved), f.live) {
			add(v, false)
		}
		for _, o := range f.old {
			add(o.body, o.code != f.live.code)
		}
	}
	for _, m := range s.modules() {
		for source := range m.prog.Objects {
			p := m.parts[source]
			add := func(name string, k *link.Known) {
				if s.replaced[k.Addr] != nil {
					return
				}
				plain := frames(p) && !m.prog.Optimised[source]
				if !s.added(k.Addr) { // the unit may have been optimised when the program was built
					plain = frames(p) && p.unit.Optimised() == "" && p.unit.optimised == nil
				}
				plain = plain && !m.prog.Fitted(source, name)
				out = append(out, copied{span{k.Addr, k.Addr + k.Size}, k.Addr, name, plain, false, sync.OnceValue(func() *body {
					return s.firstCopy(p, link.Redirect{Name: name, Source: source, At: k.Addr, Size: k.Size})
				})})
			}
			for _, f := range m.prog.Functions(source) {
				add(f.Names[0].Name, f.Known)
			}
			for n, k := range m.prog.Locals[source] {
				if obj.IsStartup(n) {
					add(n, k)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b copied) int { return cmp.Compare(a.from, b.from) })
	return out
}
