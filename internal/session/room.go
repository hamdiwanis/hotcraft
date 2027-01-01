package session

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
)

// room is memory in the program for new code and its data. What was written
// there stays, as something may still use it.
type room struct{ code, codeEnd, data, dataEnd uint64 }

// rooms is what the program or a library has of it.
type rooms struct {
	all    []room // new code goes to the last one
	spare  room   // for when that is full
	warned int    // how many it had at the last warning
	blocks bool   // it had one about the memory of each thread

	region uint64 // memory for the slots of its functions, or 0
	slots  span   // they and the new code must reach each other
}

const (
	libraryRoom = 8 << 20
	reserve     = 1 << 20 // the least that another room has for code and for data
)

func halves(at, size uint64) room { return room{at, at + size/2, at + size/2, at + size} }

func (r room) fits(need uint64) bool { return r.codeEnd-r.code >= need && r.dataEnd-r.data >= need }

func (r room) empty() bool { return r.code == r.codeEnd && r.data == r.dataEnd }

func (r room) span() span { return span{r.code, r.dataEnd} }

func (o span) with(p span) span {
	switch {
	case o.from == o.to:
		return p
	case p.from == p.to:
		return o
	}
	return span{min(o.from, p.from), max(o.to, p.to)}
}

// limited makes rooms smaller, for tests. With 0, the first one of the program
// and of each library is full from the start.
func limited(size uint64) uint64 {
	if n, err := strconv.ParseUint(os.Getenv("HOTCRAFT_POOL"), 10, 64); err == nil {
		return min(size, n)
	}
	return size
}

func (s *Session) firstRoom(c *agent.Conn) {
	m, size := s.exe, c.FirstSize
	m.rooms, s.closed, s.free = rooms{}, nil, nil
	if m.prog.JumpSize == 5 {
		size /= 2
		s.gates.regions = []uint64{c.FirstPool + size}
		m.useSlots(c.FirstPool + size)
	}
	s.hookSize = min(hookRoom, size/4)
	s.roomSize, s.hookAt = size, c.FirstPool+size-s.hookSize
	r := halves(c.FirstPool, limited(size))
	r.dataEnd = min(r.dataEnd, s.hookAt)
	m.moveIn(r)
}

func (s *Session) house(m *module) {
	m.prog.NewPool = func(_ *link.Program, need uint64) error { return s.grow(m, need) }
}

func (m *module) useSlots(region uint64) {
	m.rooms.region, m.rooms.slots = region, span{region, region + 2*window}
}

func (m *module) moveIn(r room) {
	m.rooms.all = append(m.rooms.all, r)
	m.goOn(r)
}

// goOn has new code go to what is left of a room.
func (m *module) goOn(r room) {
	m.prog.Code, m.prog.CodeEnd, m.prog.DataAt, m.prog.DataEnd = r.code, r.codeEnd, r.data, r.dataEnd
}

// left is what new code can still take of the room that it goes to.
func (m *module) left() room {
	return room{m.prog.Code, m.prog.CodeEnd, m.prog.DataAt, m.prog.DataEnd}
}

// grow gives a module another room, with at least the given space for code and
// for data. What is left of the last one stays unused.
func (s *Session) grow(m *module, need uint64) error {
	h := &m.rooms
	first := len(h.all) == 0
	if first && m.prog.JumpSize == 5 {
		if err := s.findSlots(m); err != nil {
			return s.full(m, err)
		}
	}
	r := h.spare
	if r.empty() || !r.fits(need) {
		var err error
		if r, err = s.find(m, need); err != nil {
			return s.full(m, err)
		}
	} else {
		h.spare = room{}
	}
	if first && limited(1) == 0 {
		m.moveIn(room{r.code, r.code, r.data, r.data})
	}
	m.moveIn(r)
	return nil
}

func (s *Session) full(m *module, err error) error {
	if !errors.Is(err, agent.ErrRefused) {
		return err
	}
	of, near := s.whose(m)
	return &link.Restart{Reasons: []string{"the memory for new code" + of + " is full, and no more is free near " + near}}
}

func (s *Session) whose(m *module) (of, near string) {
	if near = "the program"; m != s.exe {
		of, near = " of "+m.name(), "it"
	}
	return of, near
}

// findSlots takes a region that isn't too far away for the library's rooms, or
// makes one.
func (s *Session) findSlots(m *module) error {
	h, in := &s.gates, span{m.at.From, m.at.To}
	i := slices.IndexFunc(h.regions, func(r uint64) bool {
		w := in.with(span{r, r + 2*window})
		return w.to-w.from < 1<<30
	})
	if i < 0 {
		r, err := s.Conn.NewPool(in.from, in.to, 2*window)
		if err != nil {
			return err
		}
		i, h.regions = len(h.regions), append(h.regions, r)
	}
	m.useSlots(h.regions[i])
	return nil
}

// find takes a room in reach of the module, its other rooms and its slots: what
// a closed library left, or new memory.
func (s *Session) find(m *module, need uint64) (room, error) {
	in := span{m.at.From, m.at.To}.with(m.rooms.slots).with(m.rooms.spare.span())
	for _, r := range m.rooms.all {
		in = in.with(r.span())
	}
	need = max(need, reserve)
	for i, r := range s.free {
		if r.fits(need) && m.reach(in.with(r.span())) {
			s.free = slices.Delete(s.free, i, i+1)
			return r, nil
		}
	}
	size := uint64(libraryRoom)
	if m == s.exe {
		size = s.roomSize
	}
	if n := limited(size); n > 0 {
		size = n
	}
	const unit = 1 << 16
	size = max(size, 2*need+unit-1) &^ (unit - 1)
	for {
		at, err := s.Conn.NewPool(in.from, in.to, size)
		if err == nil {
			return halves(at, size), nil
		}
		less := max(size/2, 2*need+unit-1) &^ (unit - 1)
		if !errors.Is(err, agent.ErrRefused) || less >= size {
			return room{}, err
		}
		size = less
	}
}

// reach reports whether jumps lead from anywhere in a range to anywhere in it.
// It has the same limits as the agent's pool_near.
func (m *module) reach(o span) bool {
	most := uint64(0x7ff00000)
	if m.prog.JumpSize == 4 {
		most = 1 << 27
	}
	return o.to-o.from <= most && (o.from >= most || o.to <= most)
}

// vacate leaves the rest of a closed library's rooms to others.
func (s *Session) vacate(m *module) {
	h, left := &m.rooms, m.left()
	if len(h.all) == 0 {
		return
	}
	for _, r := range []room{left, h.spare} {
		if !r.empty() {
			s.free = append(s.free, r)
		}
	}
	last := &h.all[len(h.all)-1]
	last.codeEnd, last.dataEnd = left.code, left.data
	for _, r := range h.all {
		if i := slices.IndexFunc(s.closed, func(o room) bool { return o.codeEnd == r.code && o.dataEnd == r.data }); i >= 0 {
			s.closed[i].codeEnd, s.closed[i].dataEnd = r.codeEnd, r.dataEnd
		} else if !r.empty() {
			s.closed = append(s.closed, r)
		}
	}
}

// filling warns once most of a room is used.
func (s *Session) filling() []string {
	var out []string
	if h, used := &s.exe.rooms, *s.exe.prog.Blocks*100/link.ThreadLocals; used >= 80 && !h.blocks {
		h.blocks = true
		out = append(out, fmt.Sprintf("the memory for new thread-local variables is %d%% full: the program needs a restart before long", used))
	}
	for _, m := range s.modules() {
		h, left := &m.rooms, m.left()
		n := len(h.all)
		if n == 0 || h.warned == n || h.all[n-1].empty() {
			continue
		}
		r := h.all[n-1]
		used := max((left.code-r.code)*100/(r.codeEnd-r.code), (left.data-r.data)*100/(r.dataEnd-r.data))
		if used < 80 {
			continue
		}
		h.warned = n
		of, near := s.whose(m)
		next := "; hcc has reserved more"
		if h.spare.empty() {
			var err error
			if h.spare, err = s.find(m, 0); err != nil {
				next = ", and no more is free near " + near + ": the program needs a restart before long"
			}
		}
		out = append(out, fmt.Sprintf("the memory for new code%s is %d%% full%s", of, used, next))
	}
	return out
}

// Room is how much of the memory for new code and its data is used, in bytes.
type Room struct {
	In                             string
	Code, CodeSize, Data, DataSize uint64
}

// Rooms lists the program, the libraries that were patched, and what closed
// libraries leave.
func (s *Session) Rooms() []Room {
	var out []Room
	add := func(name string, all, free []room) {
		if len(all)+len(free) == 0 {
			return
		}
		o := Room{In: name}
		for _, r := range all {
			o.Code, o.Data = o.Code+r.codeEnd-r.code, o.Data+r.dataEnd-r.data
		}
		o.CodeSize, o.DataSize = o.Code, o.Data
		for _, r := range free {
			o.CodeSize, o.DataSize = o.CodeSize+r.codeEnd-r.code, o.DataSize+r.dataEnd-r.data
		}
		out = append(out, o)
	}
	for _, m := range s.modules() {
		if n := len(m.rooms.all); n > 0 {
			left := m.left()
			all := slices.Clone(m.rooms.all)
			all[n-1].codeEnd, all[n-1].dataEnd = left.code, left.data
			add(m.name(), all, []room{left, m.rooms.spare})
		}
	}
	add("closed libraries", s.closed, s.free)
	return out
}

// newCode is where the program has code of patches.
func (s *Session) newCode() [][2]uint64 {
	var out [][2]uint64
	for _, r := range s.filled() {
		out = append(out, [2]uint64{r.code, r.codeEnd})
	}
	return out
}

func (s *Session) filled() []room {
	all := slices.Clone(s.closed)
	for _, m := range s.modules() {
		all = append(all, m.rooms.all...)
	}
	return all
}

// placed reports whether code or data of hotcraft is at an address.
func (s *Session) placed(at uint64) bool {
	return at-s.hookAt < s.hookSize || slices.ContainsFunc(s.filled(), func(r room) bool {
		return at >= r.code && at < r.codeEnd || at >= r.data && at < r.dataEnd
	})
}

// added reports whether a function came with a patch.
func (s *Session) added(at uint64) bool {
	return slices.ContainsFunc(s.newCode(), func(p [2]uint64) bool { return at >= p[0] && at < p[1] })
}

// text is where the program and its libraries have code.
func (s *Session) text() [][2]uint64 {
	out := s.newCode()
	for _, m := range s.modules() {
		out = append(out, [2]uint64{m.at.From, m.at.To})
	}
	return out
}
