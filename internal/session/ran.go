package session

import (
	"cmp"
	"encoding/binary"
	"errors"
	"maps"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// Called is one of the program's own functions, and how often it was called.
type Called struct {
	Name  string
	File  string
	Line  int
	Calls uint64
}

// Ran says what ran between Quiet and Ran.
type Ran struct {
	Functions []Called // by file and line
	Idle      int      // how many aren't in it because they ran before Quiet too
	Blind     []string // functions that can't be watched
	Unfit     *Unfit   // where functions may have no code of their own, or nil
	Cut       bool     // a save ended it early
	Unknown   []string // files that hotcraft can't compile, so it doesn't know their functions
	Late      []string // libraries that were loaded meanwhile, and weren't watched
}

// calls counts calls. The first bytes of each function become a jump to a stub
// in the memory for patched code, which adds 1 to a counter, does what those
// bytes did, and goes on in the function. The jump is where that of a patch
// would be. If hotcraft ends meanwhile, the program can go on like that.
type calls struct {
	stubs map[[2]uint64]stub // by the address of a function and that of its live code
	code  []span             // where they are
	now   []*counted         // the functions that are watched, or nil
	on    map[*counted]bool  // whose jump is there
	in    []*module          // that were there when it began
	blind []string
	cut   bool
}

type stub struct{ at, counter uint64 }

type counted struct {
	Called
	stub
	link.Function
	in     *module
	source string
	live   uint64
	start  uint64 // the counter then
	idle   bool
}

// atOnce is how many functions are changed in one stop of the program. It
// shouldn't miss a frame.
const atOnce = 256

// Watch starts to count the calls of the program's own functions. It returns
// how many those are.
func (s *Session) Watch() (int, error) {
	if err := s.learnFor(); err != nil {
		return 0, err
	}
	if s.calls.now != nil {
		return 0, errors.New("the program is being watched already")
	}
	if s.Debugged() {
		return 0, errors.New("a debugger is attached, and its breakpoints would get in the way; detach it first")
	}
	if err := s.steady(s.watch); err != nil {
		err = errors.Join(err, s.steady(s.unwatch))
		s.calls.now = nil
		return 0, err
	}
	return len(s.calls.now), nil
}

func (s *Session) watch() error {
	c := &s.calls
	if err := s.unwatch(); err != nil { // an earlier try
		return err
	}
	c.now, c.in, c.blind, c.cut = nil, s.modules(), nil, false
	if c.on == nil {
		c.on = map[*counted]bool{}
	}
	var list []*counted
	for _, m := range c.in {
		some, err := s.stubs(m, s.own(m))
		if err != nil {
			return err
		}
		list = append(list, some...)
	}
	if len(list) == 0 {
		return errors.New("none of the program's functions can be watched")
	}
	now, err := s.counters(list)
	if err != nil {
		return err
	}
	for i, f := range list {
		f.start = now[i]
	}
	c.now = list
	for part := range slices.Chunk(list, atOnce) {
		var pairs [][2]uint64
		for _, f := range part {
			pairs = append(pairs, [2]uint64{f.Addr, f.at})
		}
		if _, err := s.jump(pairs, nil, nil); err != nil {
			return err
		}
		for _, f := range part {
			c.on[f] = true
		}
	}
	return nil
}

var errNotWatched = errors.New("the program isn't being watched, or it was started again meanwhile")

// Quiet ends the time in which nothing happens in the program. What ran until
// now runs all the time, and isn't watched any longer.
func (s *Session) Quiet() error {
	list := s.calls.now
	if list == nil {
		return errNotWatched
	} else if s.calls.cut {
		s.calls.now = nil
		return errors.New("a file was saved meanwhile; start again")
	}
	now, err := s.counters(list)
	if err != nil {
		return err
	}
	for i, f := range list {
		f.idle = now[i] != f.start
	}
	return s.steady(func() error {
		return s.unhook(slices.DeleteFunc(slices.Clone(list), func(f *counted) bool { return !f.idle }))
	})
}

// Ran stops watching and returns what ran since Quiet.
func (s *Session) Ran() (*Ran, error) {
	c := &s.calls
	if c.now == nil {
		return nil, errNotWatched
	}
	if err := s.steady(func() error { return s.unhook(c.now) }); err != nil {
		return nil, err
	}
	now, err := s.counters(c.now)
	if err != nil {
		return nil, err
	}
	r := &Ran{Blind: demangle(c.blind), Cut: c.cut, Unknown: slices.Clone(s.unread.files)}
	for _, m := range s.modules() {
		if !slices.Contains(c.in, m) {
			r.Late = append(r.Late, m.name())
			continue
		}
		for src := range m.prog.Unsure {
			if !slices.Contains(r.Unknown, src) {
				r.Unknown = append(r.Unknown, src)
			}
		}
	}
	slices.Sort(r.Unknown)
	// Each file has its own copy of a static function in a header.
	idle, ran := map[Called]bool{}, map[Called]uint64{}
	for i, f := range c.now {
		if f.idle {
			idle[f.Called] = true
		} else if now[i] != f.start {
			ran[f.Called] += now[i] - f.start
		}
	}
	r.Idle = len(idle)
	var names []string
	for f, n := range ran {
		if !idle[f] {
			f.Calls = n
			names = append(names, f.Name)
			r.Functions = append(r.Functions, f)
		}
	}
	for i, n := range demangle(names) {
		r.Functions[i].Name = n
	}
	slices.SortFunc(r.Functions, func(a, b Called) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Name, b.Name))
	})
	if u := s.Unfit(); u != nil && len(u.Optimised) > 0 {
		r.Unfit = u
	}
	c.now = nil
	return r, nil
}

// counts reports whether some calls are counted once these jumps are there.
func (s *Session) counts(pairs [][2]uint64, back []link.Redirect) bool {
	done := map[uint64]bool{}
	for _, r := range back {
		done[r.At] = true
	}
	for _, p := range pairs {
		done[p[0]] = true
		if slices.ContainsFunc(s.calls.code, func(o span) bool { return o.in(p[1:]) }) {
			return true
		}
	}
	for f := range s.calls.on {
		if !done[f.Addr] {
			return true
		}
	}
	return false
}

// unwatch is for whoever changes the start of functions next.
func (s *Session) unwatch() error {
	s.calls.cut = s.calls.now != nil
	return s.unhook(slices.Collect(maps.Keys(s.calls.on)))
}

// unhook leaves functions alone that a debugger may have a breakpoint in. They
// go on counting until it is gone.
func (s *Session) unhook(list []*counted) error {
	list = slices.DeleteFunc(slices.Clone(list), func(f *counted) bool { return !s.calls.on[f] })
	debugged := s.Debugged()
	for part := range slices.Chunk(list, atOnce) {
		var pairs [][2]uint64
		var back []link.Redirect
		for _, f := range part {
			if f.live != f.Addr {
				pairs = append(pairs, [2]uint64{f.Addr, f.live})
				continue
			}
			h := s.gates.at[f.Addr]
			now, err := s.Conn.Read(h.at, h.size())
			if err != nil {
				return err
			}
			if _, ok := h.own(now, debugged); ok || !debugged {
				back = append(back, link.Redirect{At: f.Addr})
			}
		}
		if len(pairs)+len(back) == 0 {
			continue
		}
		if _, err := s.jump(pairs, back, nil); err != nil {
			return err
		}
	}
	return nil
}

// own lists the functions that are from the project's files, and not from the
// headers of a library.
func (s *Session) own(m *module) []*counted {
	files, seen := map[string]bool{}, map[uint64]bool{}
	for _, f := range s.Files() {
		files[f] = true
	}
	var out []*counted
	for _, src := range slices.Sorted(maps.Keys(m.parts)) {
		if !m.parts[src].used {
			continue
		}
		for _, f := range m.prog.Functions(src) {
			if len(f.Names) == 0 {
				continue
			}
			name := f.Names[0].Name
			p, ok := m.prog.Objects[src].Places[name]
			if p.File = filepath.Clean(p.File); !ok || !files[p.File] || seen[f.Addr] {
				continue
			}
			seen[f.Addr] = true
			c := &counted{Called: Called{Name: name, File: p.File, Line: p.Line}, Function: f, in: m, source: src, live: f.Addr}
			if r := s.replaced[f.Addr]; r != nil {
				c.live = r.to
			}
			out = append(out, c)
		}
	}
	return out
}

// stubs gives each function its stub, and returns the list without those that
// can't have one.
func (s *Session) stubs(m *module, list []*counted) ([]*counted, error) {
	p, c := m.prog, &s.calls
	if c.stubs == nil {
		c.stubs = map[[2]uint64]stub{}
	}
	if len(m.rooms.all) == 0 && len(list) > 0 {
		if err := s.grow(m, 0); err != nil {
			return nil, err
		}
	}
	blind := len(c.blind)
	base, counter := (p.Code+p.Page-1)&^(p.Page-1), (p.DataAt+7)&^7
	var code []byte
	var out, fresh []*counted
	for _, f := range list {
		if st, ok := c.stubs[[2]uint64{f.Addr, f.live}]; ok {
			f.stub = st
			out = append(out, f)
			continue
		}
		for len(code)%16 != 0 {
			code = append(code, 0)
		}
		f.stub = stub{at: base + uint64(len(code)), counter: counter + 8*uint64(len(fresh))}
		text, err := s.Conn.Read(f.Addr, max(f.Size, p.JumpSize))
		if err != nil {
			return nil, err
		}
		b, err := s.count(f, text)
		if errors.As(err, new(*link.Restart)) {
			return nil, err
		} else if err != nil {
			c.blind = append(c.blind, f.Name)
			continue
		}
		code = append(code, b...)
		fresh = append(fresh, f)
	}
	if len(fresh) == 0 {
		return out, nil
	}
	end, dataEnd := base+uint64(len(code)), counter+8*uint64(len(fresh))
	if end > p.CodeEnd || dataEnd > p.DataEnd {
		if err := s.grow(m, uint64(max(len(code), 8*len(fresh)))+p.Page); err != nil {
			return nil, err
		}
		c.blind = c.blind[:blind]
		return s.stubs(m, list)
	}
	if err := errors.Join(s.Conn.Write(counter, make([]byte, dataEnd-counter), false), s.Conn.Write(base, code, true)); err != nil {
		return nil, err
	}
	p.Code, p.DataAt = end, dataEnd
	c.code = append(c.code, span{base - 1, end})
	for _, f := range fresh {
		c.stubs[[2]uint64{f.Addr, f.live}] = f.stub
	}
	return append(out, fresh...), nil
}

// count returns the code of a function's stub. text is what is at its address.
func (s *Session) count(f *counted, text []byte) ([]byte, error) {
	first, p := f.live == f.Addr, f.in.prog
	if first && f.Size < p.JumpSize {
		return nil, errors.New("it is too small")
	} else if first {
		if why := p.Entry(f.source, f.Known, f.Name); why != "" {
			return nil, errors.New(why)
		}
	}
	h, err := s.enter(f.in, link.Redirect{At: f.Addr, Size: f.Size, Name: f.Name, Source: f.source, Old: f.Code}, text)
	if err != nil {
		return nil, err
	}
	if !first {
		return entry.CountedJump(runtime.GOARCH, f.live, f.at, f.counter)
	}
	return entry.Counted(runtime.GOARCH, text, int(h.at-f.Addr+h.size()), f.Addr, f.at, f.counter)
}

// counters reads only the pages that have some: what is between two rooms may
// not be there.
func (s *Session) counters(list []*counted) ([]uint64, error) {
	out, at := make([]uint64, len(list)), make([]int, len(list))
	for i := range at {
		at[i] = i
	}
	slices.SortFunc(at, func(a, b int) int { return cmp.Compare(list[a].counter, list[b].counter) })
	for len(at) > 0 {
		n, from := 1, list[at[0]].counter
		for n < len(at) && list[at[n]].counter-list[at[n-1]].counter <= 4096 {
			n++
		}
		b, err := s.Conn.Read(from, list[at[n-1]].counter+8-from)
		if err != nil {
			return nil, err
		}
		for _, i := range at[:n] {
			out[i] = binary.LittleEndian.Uint64(b[list[i].counter-from:])
		}
		at = at[n:]
	}
	return out, nil
}
