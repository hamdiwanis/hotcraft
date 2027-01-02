package session

import (
	"bytes"
	"cmp"
	"debug/dwarf"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/move"
	"github.com/hamdiwanis/hotcraft/internal/obj"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// body is one copy of a function.
type body struct {
	span             // without the jump at its start, if there is one
	at        uint64 // its start
	parts     []span // what the compiler moved out of it
	code      string // the fingerprint of the version it is from
	of        *part
	since     map[uint64]int // what link.Program.Renewed says
	optimised bool
	data      []string // the names of all that it uses but functions and constants of its file, or nil if that's unknown
	run       func() (*move.Func, error)
	like      func() (*move.Func, error) // the same version, compiled as a save is
	loose     func() (loose, error)      // and for move.Arrange
	way       *way
	gone      bool   // no call is in it, and none can get there
	stub      uint64 // the code that sets the mark and goes on in it, or 0
	mark      uint64 // a byte in the program that is 1 after the first call, or 0 if there is none
}

type loose struct {
	file *obj.File
	atom *obj.Atom
	fn   *move.Func
}

// way is where calls that run an old copy go on, once they get there.
type way struct {
	to    *body
	edit  *move.Edit
	plan  *move.Plan
	jumps []span      // the code between the two copies
	flag  uint64      // where the program notes that a call went there
	was   [][2]uint64 // the code in place of the jumps, as in agent.Code
	is    [][2]uint64 // the jumps
	taken bool
	over  bool // no call is left that could
}

func (s *Session) newBody(p *part, f *obj.File, name, code string, renewed map[uint64]int, at, size uint64) *body {
	get := sync.OnceValues(func() (*move.Func, error) {
		if a := find(f, name); a != nil {
			if a.Coroutine() {
				return nil, errors.New("it is a coroutine")
			}
			fn, err := move.FromObject(f, a)
			if err == nil {
				fn.Renew(renewed)
			}
			return fn, err
		}
		return nil, errors.New("its code is unknown")
	})
	v := &body{span: span{at, at + size}, at: at, code: code, of: p, since: renewed, run: get, like: get}
	if a := find(f, name); a != nil {
		v.optimised = a.Fitted
		v.data = []string{}
		for _, r := range a.Relocs {
			if t := r.Sym.Atom; t == nil || t.Kind != obj.Text && t.Kind != obj.ROData {
				v.data = append(v.data, r.Sym.Name)
				if t != nil {
					v.data = append(v.data, t.Name())
				}
			}
		}
		slices.Sort(v.data)
		v.data = slices.Clip(slices.Compact(v.data))
	}
	v.loose = sync.OnceValues(func() (loose, error) { return s.compileLoose(v, f, name) })
	return v
}

func (v *body) uses(variable string) bool { return v.data == nil || slices.Contains(v.data, variable) }

func (v *body) in(at []uint64) bool { return v.last(at) >= 0 }

func (v *body) last(at []uint64) int {
	i := v.span.last(at)
	for _, p := range v.parts {
		i = max(i, p.last(at))
	}
	return i
}

func (v *body) add(parts []link.Span) *body {
	for _, p := range parts {
		v.parts = append(v.parts, span{p.From, p.To})
	}
	return v
}

// spans returns where calls of a copy can be.
func (v *body) spans() [][2]uint64 {
	out := [][2]uint64{{v.from, v.to}}
	for _, p := range v.parts {
		out = append(out, [2]uint64{p.from, p.to})
	}
	if v.way != nil {
		for _, j := range v.way.jumps {
			out = append(out, [2]uint64{j.from, j.to})
		}
	}
	return out
}

func (w *way) in(at []uint64) bool {
	return slices.ContainsFunc(w.jumps, func(j span) bool { return j.in(at) })
}

func find(f *obj.File, name string) *obj.Atom {
	if f == nil {
		return nil
	}
	i := slices.IndexFunc(f.Atoms, func(a *obj.Atom) bool { return a.Name() == name })
	if i < 0 {
		return nil
	}
	return f.Atoms[i]
}

// original is the program's own copy of a function.
func (s *Session) original(p *part, r link.Redirect, code string) *body {
	v := s.newBody(p, p.built, r.Name, code, nil, r.At, r.Size).add(p.in.prog.Parts(p.unit.Source, r.Name))
	v.optimised = v.optimised || p.unit.Optimised() != "" || p.unit.optimised != nil
	v.run = sync.OnceValues(func() (*move.Func, error) {
		if runtime.GOOS != "linux" {
			return s.fromBuild(p, r)
		}
		path, err := s.file(p.in)
		if err != nil {
			return nil, err
		}
		return move.FromProgram(path, r.Name, r.At-p.in.at.Slide, r.Size)
	})
	return v
}

// file returns the path of what the program has loaded (Linux). It may have
// been replaced since.
func (s *Session) file(m *module) (string, error) {
	if m == s.exe {
		return pause.Proc(int(s.Conn.PID), "exe"), nil
	}
	fi, err := os.Stat(m.path)
	if err == nil && (uint64(fi.Size()) != m.at.Size || uint64(fi.ModTime().UnixNano()) != m.at.ModifiedAt) {
		err = fmt.Errorf("%s was built again", m.name())
	}
	return m.path, err
}

// fromBuild describes the program's own copy of a function from the object
// file that the build made (macOS: the program has no debug information).
func (s *Session) fromBuild(p *part, r link.Redirect) (*move.Func, error) {
	if len(p.unit.objects) == 0 {
		return nil, errors.New("the object file it was built from is unknown")
	}
	code, err := s.Conn.Read(r.At, r.Size)
	if err != nil {
		return nil, err
	}
	err = errors.New("the object file it was built from is gone")
	for _, o := range p.unit.objects {
		f, oerr := obj.OpenDebug(o)
		if oerr != nil {
			continue
		}
		if a := find(f, r.Name); a != nil {
			var fn *move.Func
			if fn, err = move.FromObject(f, a); err == nil && !fn.Is(code, int(p.in.prog.JumpSize)) {
				err = errors.New("the program was built again since it started")
			}
			if err == nil {
				return fn, nil
			}
		}
	}
	return nil, err
}

// partOf returns the part that a module has or had of a source, or gets with a
// patch.
func (s *Session) partOf(m *module, source string, units map[*part]*unit) *part {
	if p := m.parts[source]; p != nil {
		return p
	}
	for p := range units {
		if p.in == m && p.unit.Source == source {
			return p
		}
	}
	for _, p := range slices.Backward(s.around.left) {
		if p.in == m && p.unit.Source == source {
			return p
		}
	}
	return nil
}

// prepare describes the versions of the functions that a patch makes live. One
// without a new body goes back to the program's own.
func (s *Session) prepare(m *module, p *link.Patch, units map[*part]*unit) {
	if s.replaced == nil {
		s.replaced = map[uint64]*replaced{}
	}
	for i, r := range slices.Concat(p.Redirects, p.Originals) {
		of := s.partOf(m, r.Source, units)
		f := s.replaced[r.At]
		if f == nil {
			f = &replaced{in: m, at: r.At, name: r.Name, source: r.Source, to: r.At}
			f.live = s.firstCopy(cmp.Or(s.partOf(m, cmp.Or(r.From, r.Source), nil), of), r)
			s.replaced[r.At] = f
		}
		at := cmp.Or(r.Body, r.At)
		was := f.copy(at)
		if was != nil && was.stub != 0 {
			p.Redirects[i].To = was.stub
		}
		if f.next = was; was != nil && !was.gone {
			continue
		}
		if at == r.At {
			f.next = s.original(of, r, r.Is)
			continue
		}
		now := m.prog.Objects[r.Source]
		if units[of] != nil {
			now = of.next.file
			now.Keep(of.next.debug.read())
		}
		f.next = s.newBody(of, now, r.Name, r.Is, r.Renewed, r.Body, r.ToSize).add(r.Parts)
		f.next.optimised = f.next.optimised || units[of] != nil && units[of].Optimised() != ""
		f.next.stub, f.next.mark = r.Stub, r.Mark
		if was != nil {
			f.next.way, f.next.stub, f.next.mark = was.way, was.stub, was.mark
			*was = *f.next
			f.next = was
		}
	}
}

// firstCopy is the copy of a function that the program has before a patch replaces it.
func (s *Session) firstCopy(from *part, r link.Redirect) *body {
	if !s.added(r.At) {
		return s.original(from, r, r.Was)
	}
	prog, source := from.in.prog, cmp.Or(r.From, r.Source)
	was := prog.Objects[source]
	v := s.newBody(from, was, r.Name, r.Was, prog.Renewed(source, find(was, r.Name)), r.At, r.Size).add(prog.Parts(source, r.Name))
	v.optimised = v.optimised || prog.Optimised[source]
	return v
}

// drop frees the object file that a copy was made from.
func (v *body) drop() {
	gone := errors.New("no call was left in it")
	v.gone, v.data = true, nil
	v.run = func() (*move.Func, error) { return nil, gone }
	v.like, v.loose = v.run, func() (loose, error) { return loose{}, gone }
	if v.way != nil {
		v.way.edit, v.way.plan = nil, nil
	}
}

// current returns the copy that the only call of a function is in, or will be
// once its loop begins again.
func (f *replaced) current() *body {
	v := f.live
	if len(f.old) > 0 {
		v = f.old[0].body
	}
	for v.way != nil {
		v = v.way.to
	}
	return v
}

// lead is a plan for a way.
type lead struct {
	run, to *body
	edit    *move.Edit
	plan    *move.Plan
	loose   *loose // the copy that it leads to, if that is still to be made
}

// lead looks for a way from one version of f to another. stacks is where calls
// are, as far as that is known.
func (s *Session) lead(f *replaced, v, to *body, stacks []pause.Stack) (*lead, error) {
	if v.optimised || to.optimised {
		return nil, errors.New("its file is built with optimisation")
	}
	run, err := v.run()
	if err != nil {
		return nil, err
	}
	old, err := v.like()
	if err != nil {
		return nil, err
	}
	new, err := to.like()
	if err != nil {
		return nil, err
	}
	l := &lead{run: v, to: to}
	if l.edit, err = move.NewEdit(run, old, new); err != nil {
		return nil, err
	}
	l.edit.Whole = !s.traces()
	for _, o := range f.copies() {
		if o.way != nil && o.way.to == v && o.way.plan != nil {
			for _, j := range o.way.plan.Jumps {
				l.edit.Entered = append(l.edit.Entered, j.To)
			}
		}
	}
	there, err := to.run()
	if err != nil {
		return nil, err
	}
	l.plan, err = l.edit.Direct(there)
	if new.Loose() && (errors.Is(err, move.ErrMoved) || err == nil && errors.Is(l.stays(v.calls(stacks), false), move.ErrMoved)) {
		var p *move.Plan
		c, lerr := to.loose()
		if lerr == nil {
			p, lerr = l.edit.Arrange(c.fn)
		}
		if lerr == nil && !f.fits(p.Deeper, to, stacks) {
			lerr = errors.New("its stack frame would get too large for the stack of its thread")
			if slices.ContainsFunc(stacks, func(t pause.Stack) bool { return t.Lost }) {
				lerr = unseen(stacks)
			}
		}
		if lerr == nil && (err != nil || len(p.Jumps) > len(l.plan.Jumps)) {
			l.plan, l.loose, err = p, &c, nil
		} else if err != nil {
			err = lerr
		}
	}
	if err != nil {
		return nil, err
	}
	return l, nil
}

// copies returns all copies of a function.
func (f *replaced) copies() []*body {
	out := append([]*body{f.live}, f.moved...)
	for _, c := range f.old {
		out = append(out, c.body)
	}
	return out
}

// fits reports whether the calls in old code can get frames that are deeper
// than usual. What they call needs room below them, and so do signals.
func (f *replaced) fits(d move.Depth, to *body, stacks []pause.Stack) bool {
	if d.More <= 0 {
		return true
	}
	if len(stacks) == 0 { // unknown
		return false
	}
	old := slices.DeleteFunc(f.copies(), func(v *body) bool { return v == to })
	in := func(pc uint64) bool {
		return slices.ContainsFunc(old, func(v *body) bool { return v.in([]uint64{pc}) || v.way != nil && v.way.in([]uint64{pc}) })
	}
	var own []uint64
	for _, t := range stacks {
		own = append(own, t.Own)
	}
	rooms := map[uint64]uint64{} // below the last call; one that crashed is in two lists
	for _, t := range stacks {
		if t.Lost || slices.ContainsFunc(t.Maybe, in) {
			return false
		}
		n, low := int64(0), uint64(math.MaxUint64)
		for i, pc := range t.At {
			if in(pc) && i < len(t.SP) {
				n, low = n+1, min(low, t.SP[i])
			} else if in(pc) {
				return false
			}
		}
		if n > 0 {
			room := low - min(low, t.Low)
			if t.Low == 0 {
				room = pause.Room(t.PID, low, t.Own, own)
			}
			rooms[low] = max(rooms[low], room/uint64(n))
		}
	}
	for _, room := range rooms {
		if int64(room)-d.Anyway < d.Extra*16 {
			return false
		}
	}
	return true
}

// traces reports whether hotcraft pauses the program from outside.
func (s *Session) traces() bool {
	return runtime.GOOS == "linux" && s.pauser != nil && s.fallback == ""
}

// stays returns why one of the calls may not get to a jump, or, if certain is
// true, why it can't. Otherwise it returns nil.
func (l *lead) stays(at []int, certain bool) error {
	if !slices.ContainsFunc(at, func(pc int) bool {
		can, sure := l.edit.Reaches(l.plan, pc)
		return !can || !sure && !certain
	}) {
		return nil
	}
	if l.plan.Why == nil {
		return errors.New("it has left its loop")
	}
	return l.plan.Why
}

// calls returns where threads are in a copy.
func (v *body) calls(stacks []pause.Stack) (at []int) {
	for _, t := range stacks {
		for _, pc := range t.At {
			if v.span.in([]uint64{pc}) {
				at = append(at, int(pc-v.at))
			}
		}
	}
	return at
}

// moveLoops lets calls that run old code go on in the new one, where that is
// safe: loops that don't end would never get it otherwise.
func (s *Session) moveLoops(r *Result, redirects []link.Redirect) {
	var funcs []*replaced
	for _, d := range redirects {
		funcs = append(funcs, s.replaced[d.At])
	}
	for _, f := range s.replaced {
		if !slices.Contains(funcs, f) && slices.ContainsFunc(f.old, func(c *old) bool { return blocked(c.why) }) {
			funcs = append(funcs, f)
		}
	}
	if len(funcs) == 0 {
		return
	}
	s.Conn.Forks.Settle(0) // or one still gets into the old code
	stacks, err := s.stacks()
	known := err == nil
	if known {
		s.finish(stacks)
	}
	main := s.replaced[s.main()]
	// Look goes on to look for the others.
	seen := func(f *replaced) bool { return known && (f != main || !f.lost(ownStacks(stacks))) }
	var busy []*replaced
	brief := false // most calls end soon, and need nothing
	for _, f := range funcs {
		if f == main && r.Stays != "" || len(f.stuck(stacks, seen(f))) == 0 {
			continue
		}
		busy, brief = append(busy, f), brief || f != main
	}
	if brief && known {
		time.Sleep(30 * time.Millisecond)
		if stacks, err = s.stacks(); err != nil {
			return
		}
	}
	var ways []*way
	names := map[*way]string{}
	for _, f := range busy {
		at := stacks
		if f == main {
			at = ownStacks(stacks)
		}
		for _, c := range f.stuck(at, seen(f)) {
			c.told, c.done, c.busy, c.since = false, false, 0, time.Now()
			if f == main {
				c.since = time.Time{} // nothing to wait for
			}
			if c.why = s.move(f, c.body, at); c.way != nil {
				ways, names[c.way] = append(ways, c.way), f.name
			} else if f == main {
				r.Stays, r.Why, c.done = demangle([]string{f.name})[0], c.why, !s.Rebuilds || blocked(c.why)
			}
		}
	}
	for end := time.Now().Add(150 * time.Millisecond); len(ways) > 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
		ways = slices.DeleteFunc(ways, func(w *way) bool {
			if s.taken(w) && !slices.Contains(r.Moved, names[w]) {
				r.Moved = append(r.Moved, names[w])
			}
			return w.taken
		})
	}
	r.Moved = demangle(r.Moved)
}

// stuck returns the old copies that calls run in, or can still get to, and
// that they can't leave yet.
func (f *replaced) stuck(stacks []pause.Stack, known bool) (out []*old) {
	reached := map[*body]bool{}
	for _, c := range f.old { // a way leads to a later one
		there := func(t pause.Stack) bool { return c.in(t.At) || c.in(t.Maybe) }
		if c.gone || known && !slices.ContainsFunc(stacks, there) && !reached[c.body] {
			continue
		}
		if c.way != nil {
			reached[c.way.to] = true
		} else if c.code != f.live.code {
			out = append(out, c)
		}
	}
	return out
}

func (s *Session) taken(w *way) bool {
	if !w.taken {
		var there atomic.Bool
		look := func(c *agent.Conn) {
			if b, err := c.Read(w.flag, 4); err == nil && len(b) == 4 && b[0] != 0 {
				there.Store(true)
			}
		}
		look(s.Conn)
		s.Conn.Forks.Each(look)
		w.taken = there.Load()
	}
	return w.taken
}

// move leads the calls that run in v to the live code. It returns why some
// can't get there.
func (s *Session) move(f *replaced, v *body, stacks []pause.Stack) error {
	l, err := s.lead(f, v, f.live, stacks)
	if err != nil {
		return err
	}
	to := f.live
	if l.loose != nil {
		if to, err = s.copy(l); err != nil {
			return err
		}
	}
	jumps := l.plan.Jumps
	run, err := v.run()
	if err != nil {
		return err
	}
	mirrors, sizes := make([]uint64, len(jumps)), make([]uint64, len(jumps))
	for i, j := range jumps {
		sizes[i] = f.in.prog.JumpSize
		if !j.Whole { // a debugger can have a breakpoint in the middle later
			to, prefixes := s.mirror(f.in, v.at+uint64(j.At), func() int { return j.Prefixes })
			mirrors[i] = to
			sizes[i] += uint64(prefixes)
		}
	}
	was, err := s.intact(f, v, run, jumps, sizes)
	if err != nil {
		return err
	}
	size := len(jumps) * move.TrampolineSize
	room, flag, err := f.in.prog.Room(size)
	if err != nil {
		return err
	}
	var code []byte
	var pairs, is [][2]uint64
	between := []span{{room - 1, room + uint64(size)}}
	for i, j := range jumps {
		here := room + uint64(i*move.TrampolineSize)
		b, err := l.plan.Trampoline(j, run, here, to.at+uint64(j.To), flag)
		if err != nil {
			return err
		}
		code = append(code, append(b, make([]byte, move.TrampolineSize-len(b))...)...)
		at := v.at + uint64(j.At)
		if to := mirrors[i]; to != 0 {
			between, pairs = append(between, span{to - 1, to + 5}), append(pairs, [2]uint64{to, here})
			here = agent.Prefixed(to, int(sizes[i]-f.in.prog.JumpSize))
		}
		pairs = append(pairs, [2]uint64{at, here})
		is = append(is, [2]uint64{at, jumpCode(at, here, f.in.prog.JumpSize)})
	}
	if err := errors.Join(s.Conn.Write(flag, make([]byte, 8), false), s.Conn.Write(room, code, true)); err != nil {
		return err
	}
	if err := s.mark(false, nil, false); err != nil {
		return err
	}
	pauser := s.pauser
	if s.traces() {
		pauser = only{pauser}
	}
	c := agent.Code{Jumps: pairs, Was: was, Uses: map[uint64][]uint64{}}
	for _, p := range pairs {
		c.Uses[p[0]] = append([]uint64{f.in.at.From}, f.in.needs...)
	}
	if _, err := s.Conn.Redirect(c, f.in.prog.JumpSize, pauser, &s.fallback, nil); err != nil {
		_, broken := s.intact(f, v, run, jumps, sizes)
		return cmp.Or(broken, err)
	}
	for i, j := range jumps {
		for off := range open(v.at+uint64(j.At), mirrors[i], int(sizes[i]-f.in.prog.JumpSize)) {
			if l := run.Line(j.At + off); l != "" && !j.Whole {
				s.gates.expose(f.name, l)
			}
		}
	}
	v.way = &way{to: to, edit: l.edit, plan: l.plan, jumps: between, flag: flag, was: was, is: is}
	for _, j := range between {
		f.in.prog.Extend(f.at, link.Span{From: j.from, To: j.to, Name: f.name})
	}
	if to != f.live {
		f.in.prog.Extend(f.at, link.Span{From: to.from, To: to.to, Name: f.name})
		f.moved = append(f.moved, to)
	}
	return l.stays(v.calls(stacks), false)
}

// only is for a plan that needs this way of pausing.
type only struct{ pause.Pauser }

func (p only) Do(busy pause.Busy, f func() error) (time.Duration, error) {
	d, err := p.Pauser.Do(busy, f)
	if errors.Is(err, pause.ErrUnavailable) {
		err = &Debugger{"a debugger was attached just now; save again"}
	}
	return d, err
}

// intact returns the code that the jumps replace. A debugger would write its
// byte back into the middle of a jump.
func (s *Session) intact(f *replaced, v *body, run *move.Func, jumps []move.Jump, sizes []uint64) (was [][2]uint64, err error) {
	for i, j := range jumps {
		at := v.at + uint64(j.At)
		b, err := s.Conn.Read(at, sizes[i])
		if err != nil {
			return nil, err
		}
		if run.Breakpoint(b, j.At) {
			return nil, breakpointIn(f)
		}
		was = append(was, [2]uint64{at, word(b)})
	}
	return was, nil
}

// undo returns the code to put back into old copies that a patch makes live
// again, and what must be there until then. The jump in such a loop would lead
// new calls to the version that came after it.
func (s *Session) undo(rs []link.Redirect, debugged bool) (back, was [][2]uint64, err error) {
	for _, r := range rs {
		f := s.replaced[r.At]
		if f == nil || f.next == nil || f.next.way == nil {
			continue
		}
		for _, is := range f.next.way.is {
			b, err := s.Conn.Read(is[0], is[1]>>56)
			if err != nil {
				return nil, nil, err
			}
			if word(b) != is[1] {
				return nil, nil, breakpointIn(f)
			}
			if debugged && bytes.Contains(b, []byte{entry.Breakpoint, entry.Breakpoint, entry.Breakpoint}) {
				return nil, nil, &Debugger{fmt.Sprintf("a debugger may have a breakpoint in the loop of %s; detach it and save again", demangle([]string{f.name})[0])}
			}
		}
		back, was = append(back, f.next.way.was...), append(was, f.next.way.is...)
	}
	return back, was, nil
}

// word returns up to 7 bytes as the agent takes them.
func word(b []byte) uint64 {
	w := [8]byte{7: byte(len(b))}
	copy(w[:7], b)
	return binary.LittleEndian.Uint64(w[:])
}

// jumpCode returns the word of a jump of agent.Code. size is without prefixes.
func jumpCode(at, to, size uint64) uint64 {
	if size == 4 {
		return word(binary.LittleEndian.AppendUint32(nil, uint32(0x14000000|(to-at)>>2&0x03ffffff)))
	}
	prefixes := to >> 62
	b := append(bytes.Repeat([]byte{0x48}, int(prefixes)), 0xe9)
	return word(binary.LittleEndian.AppendUint32(b, uint32(to-at-prefixes-size)))
}

func breakpointIn(f *replaced) error {
	return &Debugger{fmt.Sprintf("a debugger has a breakpoint in the loop of %s; delete it and save again", demangle([]string{f.name})[0])}
}

// copy loads the copy of the live code whose variables are where the running
// call has them.
func (s *Session) copy(l *lead) (*body, error) {
	a := l.loose.atom
	a.Data = l.plan.Target.Code
	for _, fr := range l.loose.file.Frames[a] {
		l.plan.Target.Unwind(fr.FDE.Data)
	}
	var progs []*link.Program
	for _, m := range s.modules() {
		progs = append(progs, m.prog)
	}
	patch, at, err := link.Copy(progs, l.to.of.in.prog, l.to.of.unit.Source, l.loose.file, a)
	if err != nil {
		return nil, readable(err)
	}
	if err := s.writeOne(patch); err != nil {
		return nil, err
	}
	for _, f := range patch.Loaded {
		f.Correct = func(d *dwarf.Data) error { return l.plan.Target.Correct(d, at) }
	}
	s.news = append(s.news, patch)
	v := *l.to
	v.span, v.at, v.way = span{at, at + a.Size}, at, nil
	v.run = func() (*move.Func, error) { return l.plan.Target, nil }
	return &v, nil
}

// compileLoose compiles a version of a function so that its variables can be
// moved in its stack frame.
func (s *Session) compileLoose(v *body, live *obj.File, name string) (l loose, err error) {
	u := v.of.unit
	fn, err := v.like()
	if err != nil {
		return l, err
	}
	stale, failed := errors.New("its source changed again"), errors.New("its file didn't compile in the way that this needs")
	if !u.current() {
		return l, stale
	}
	last := u.last.file.Follow(live)
	a := find(last, name)
	if a == nil || link.Version(last.Fingerprint(a), v.since) != v.code {
		return l, stale
	}
	own := name
	for n := range u.last.file.Defs {
		if last.Current(n) == name {
			own = n
		}
	}
	dir, err := os.MkdirTemp(s.tmp, "l")
	if err != nil {
		return l, err
	}
	defer os.RemoveAll(dir)
	asm, o := filepath.Join(dir, "a.s"), filepath.Join(dir, "a.o")
	args, p, err := s.withHeader(s.ctx, u, u.Assembly(asm, fn.LooseOptions()))
	if err != nil {
		return l, failed
	}
	defer s.shared().release(p)
	args, uses, err := s.withModules(s.ctx, &u.Entry, args, dir)
	if err != nil {
		return l, failed
	}
	defer s.releaseAll(uses)
	clang, err := s.isClang(s.ctx, &u.Entry)
	if err != nil {
		return l, failed
	}
	if err := s.compiler(s.ctx, &u.Entry, u.AllTypes(args, clang, s.hidesCxx(u))); err != nil {
		return l, failed
	}
	if !u.current() {
		return l, stale
	}
	b, err := os.ReadFile(asm)
	if err != nil {
		return l, err
	}
	if err := os.WriteFile(asm, []byte(move.Loosen(string(b), own)), 0o600); err != nil {
		return l, err
	}
	if _, err := s.exec(s.ctx, u.Dir, append(slices.Clone(u.Compiler()), "-c", asm, "-o", o)); err != nil {
		return l, failed
	}
	f, err := obj.OpenDebug(o)
	if err != nil {
		return l, err
	}
	secs, serr := f.Sections()
	f.Sections = func() ([]obj.DebugSection, error) { return secs, serr }
	l.file = f.Follow(live)
	if l.atom = find(l.file, name); l.atom == nil {
		return l, errors.New("its code is unknown")
	}
	l.fn, err = move.FromObject(l.file, l.atom)
	return l, err
}
