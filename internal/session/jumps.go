package session

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// gate is where the jump of a function is, and what it leads to.
// Debuggers write breakpoints into the code as single bytes, most of them right
// behind "push rbp; mov rbp, rsp", and put back what was there whenever they like.
// So on x86-64 the jump goes behind "push rbp", where that byte is the third of its
// distance, and both values of it lead to a slot that jumps to the new code. A
// function that begins in another way gets a jump whose distance is all
// breakpoints, if there is memory at that distance.
type gate struct {
	name string
	at   uint64
	was  []byte    // in place of the jump
	to   [2]uint64 // slots for the byte that was there and for a breakpoint, or 0
	pop  uint64    // how many bytes of a slot come before its jump
	set  bool
}

type gates struct {
	at      map[uint64]*gate
	regions []uint64 // memory for slots
	taken   map[uint64]bool
	ready   map[uint64]bool // pages of slots
	blocks  map[uint64]bool // of memory at the distance of breakpoints
}

const (
	slotSize  = 8
	window    = 1 << 24            // what the lower 3 bytes of a distance reach
	backwards = 1<<32 - 0xcccccccc // how far back a distance of breakpoints leads
	block     = 1 << 16
)

func (s *Session) gate(mods []*module, patches []*link.Patch) error {
	var loops []string
	for i, p := range patches {
		for _, r := range p.Redirects {
			if s.gates.at[r.At] != nil {
				continue
			}
			code, err := s.Conn.Read(r.At, max(r.Size, s.exe.prog.JumpSize))
			if err != nil {
				return err
			}
			if _, err := s.enter(mods[i], r, code); err == errLoop {
				loops = append(loops, r.Name)
			} else if err != nil {
				return err
			}
		}
	}
	if len(loops) > 0 {
		loops = demangle(loops)
		for i := range loops {
			loops[i] += " " + errLoop.Error()
		}
		return &link.Restart{Reasons: loops}
	}
	return nil
}

var errLoop = errors.New("has a loop at its very start, and a call that is still in it would crash")

// enter returns the gate of a function. code is what is at its address, from which
// it takes a debugger's breakpoints.
func (s *Session) enter(m *module, r link.Redirect, code []byte) (*gate, error) {
	if h := &s.gates; h.at == nil {
		h.at, h.taken, h.ready, h.blocks = map[uint64]*gate{}, map[uint64]bool{}, map[uint64]bool{}, map[uint64]bool{}
	} else if h := h.at[r.At]; h != nil {
		return h, nil
	}
	h := &gate{name: r.Name, at: r.At}
	if m.prog.JumpSize == 4 {
		if bytes.Equal(code[:4], brk) && len(r.Old) >= 4 {
			copy(code, r.Old[:4])
		}
	} else {
		entry.Heal(code, r.Old)
		place := entry.Place(code)
		switch {
		case place > 0 && reaches(m.rooms.region, r.At):
			h.at += uint64(place)
			h.pop = 1
			var err error
			if h.to, err = s.slots(m, h.at+5, code[place+3]); err != nil {
				return nil, err
			}
		case entry.Into(code, 1, 5):
			return nil, errLoop
		default:
			h.to = s.mirror(m, h.at+5)
		}
	}
	h.was = bytes.Clone(code[h.at-r.At:][:m.prog.JumpSize])
	s.gates.at[r.At] = h
	return h, nil
}

// slots returns what a jump that ends at end reaches with was and with a breakpoint in its third byte.
func (s *Session) slots(m *module, end uint64, was byte) ([2]uint64, error) {
	h := &s.gates
	out, ok := h.free(m.rooms.region, end, was)
	if !ok {
		return out, &link.Restart{Reasons: []string{"the memory for the jumps to new code is full"}}
	}
	for _, a := range out {
		h.taken[a] = true
		if page := a &^ (s.exe.prog.Page - 1); !h.ready[page] {
			if err := s.Conn.Write(page, bytes.Repeat(slot, int(s.exe.prog.Page)/slotSize), true); err != nil {
				return out, err
			}
			h.ready[page] = true
		}
	}
	return out, nil
}

// mirror returns the slot that a distance of breakpoints leads to, or 0 if that memory is taken
// or too far from the new code. Rooms that come later will be in its reach.
func (s *Session) mirror(m *module, end uint64) [2]uint64 {
	to := end - backwards
	for _, r := range append(slices.Clone(m.rooms.all), m.rooms.spare) {
		for _, code := range []uint64{r.code, r.codeEnd} {
			if far := int64(code - to - 5); !r.empty() && far != int64(int32(far)) {
				return [2]uint64{}
			}
		}
	}
	for at := to &^ (block - 1); at < to+slotSize; at += block {
		if !s.gates.blocks[at] && s.Conn.Map(at, block) != nil {
			return [2]uint64{}
		}
		s.gates.blocks[at] = true
	}
	m.rooms.slots = m.rooms.slots.with(span{to, to + slotSize})
	return [2]uint64{to, to}
}

// reaches reports whether a jump at an address reaches all of a region.
func reaches(region, at uint64) bool {
	far := int64(region - at)
	return region != 0 && far > -1<<31+2*window && far < 1<<31-3*window
}

// has reports whether an address is in one of the slots.
func (h *gates) has(at uint64) bool {
	return h.blocks[at&^(block-1)] || slices.ContainsFunc(h.regions, func(r uint64) bool { return at-r < 2*window })
}

// forget is for functions that a closed library had. Its slots aren't free if a
// process may still have it.
func (h *gates) forget(inside func(at uint64) bool, free bool) {
	maps.DeleteFunc(h.at, func(at uint64, g *gate) bool {
		if inside(at) && g.pop != 0 && free {
			delete(h.taken, g.to[0])
			delete(h.taken, g.to[1])
		}
		return inside(at)
	})
}

func (h *gates) free(region, end uint64, was byte) ([2]uint64, bool) {
	base := end + (region-end+window-1)&^(window-1)
	for low := -base % slotSize; low < 1<<16; low += slotSize {
		out := [2]uint64{base + uint64(was)<<16 + low, base + entry.Breakpoint<<16 + low}
		if !h.taken[out[0]] && !h.taken[out[1]] {
			return out, true
		}
	}
	return [2]uint64{}, false
}

var (
	slot = []byte{0x5d, 0xcc, 0xcc, 0xcc, 0xcc, 0xcc, 0xcc, 0xcc} // pop rbp, and room for a jump
	brk  = []byte{0, 0, 0x20, 0xd4}                               // a breakpoint on arm64
)

func (s *Session) steps(p *link.Patch, to uint64) (out []uint64) {
	for _, r := range p.Redirects {
		if r.Body != to {
			continue
		}
		if h := s.gates.at[r.At]; h != nil && h.to[0] != 0 {
			out = slices.Compact(slices.Clone(h.to[:]))
		}
		for at := r.Stub; at != 0 && at < r.Stub+link.MarkSize; at += slotSize {
			out = append(out, at)
		}
	}
	return out
}

// jump makes functions lead to new code, and puts the start of others back.
func (s *Session) jump(pairs [][2]uint64, back []link.Redirect, old *agent.Avoid, empty ...pause.Code) (time.Duration, error) {
	memo := s.memo
	s.memo.Counting = s.counts(pairs, back)
	err := s.mark(false, s.hooks.later, false)
	took := time.Duration(0)
	if err == nil {
		took, err = s.redirect(pairs, back, old, empty...)
	}
	if err != nil {
		s.memo = memo
	}
	return took, err
}

func (s *Session) redirect(pairs [][2]uint64, back []link.Redirect, old *agent.Avoid, empty ...pause.Code) (time.Duration, error) {
	for n := 1; ; n++ {
		debugged := s.Debugged()
		s.quiet(debugged)
		c, err := s.jumps(pairs, back, debugged)
		if err != nil {
			return 0, err
		}
		if s.pauser != nil {
			s.fallback = ""
		}
		d, err := s.Conn.Redirect(c, s.exe.prog.JumpSize, s.pauser, &s.fallback, old, empty...)
		if err == nil {
			done := map[uint64]bool{}
			for _, p := range pairs {
				done[p[0]] = true
				if h := s.gates.at[p[0]]; h != nil {
					h.set = true
				}
			}
			for _, r := range back {
				done[r.At] = true
				s.gates.at[r.At].set = false
			}
			maps.DeleteFunc(s.calls.on, func(f *counted, _ bool) bool { return done[f.Addr] })
			if debugged && s.fallback != "" {
				s.fallback = "a debugger is attached"
			}
			return d, nil
		}
		if errors.Is(err, agent.ErrBlind) && (debugged || s.Debugged()) {
			return 0, &Debugger{"the change needs a moment when none of the changed functions run, and hcc can't see which ones do while a debugger is attached; detach it and save again"}
		}
		// The program may have been stopped meanwhile, or some of its threads.
		if !errors.Is(err, agent.ErrRefused) || !debugged && !s.Debugged() {
			return 0, err
		}
		if n == 3 {
			return 0, &Debugger{fmt.Sprintf("%v, with a debugger attached; save again later", err)}
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// jumps returns the jumps to write, and what must still be there when they are.
func (s *Session) jumps(pairs [][2]uint64, back []link.Redirect, debugged bool) (c agent.Code, err error) {
	lead := slices.Clone(back)
	for _, p := range pairs {
		lead = append(lead, link.Redirect{At: p[0]})
	}
	if c.Back, c.Was, err = s.undo(lead); err != nil {
		return c, err
	}
	for _, r := range back {
		h := s.gates.at[r.At]
		now, err := s.Conn.Read(h.at, s.exe.prog.JumpSize)
		if err != nil {
			return c, err
		}
		code, ok := h.own(now, debugged)
		if !ok {
			return c, &Debugger{fmt.Sprintf("a debugger may have a breakpoint at the start of %s; detach it and save again", demangle([]string{h.name})[0])}
		}
		c.Was = append(c.Was, [2]uint64{h.at, word(now)})
		c.Back = append(c.Back, [2]uint64{h.at, word(code)})
	}
	for _, p := range pairs {
		h := s.gates.at[p[0]]
		if h == nil {
			c.Jumps = append(c.Jumps, p)
			continue
		}
		slotted := h.to[0] != 0
		if !slotted {
			c.Jumps = append(c.Jumps, [2]uint64{h.at, p[1]})
		} else if c.Jumps = append(c.Jumps, [2]uint64{h.to[0] + h.pop, p[1]}); h.to[1] != h.to[0] {
			c.Jumps = append(c.Jumps, [2]uint64{h.to[1] + h.pop, p[1]})
		}
		if h.set && (slotted || !debugged) {
			continue
		}
		now, err := s.Conn.Read(h.at, s.exe.prog.JumpSize)
		if err != nil {
			return c, err
		}
		slot, ok := h.look(now)
		if !ok {
			return c, &Debugger{fmt.Sprintf("a debugger has a breakpoint at the start of %s; delete it and save again", demangle([]string{h.name})[0])}
		}
		if slotted {
			c.Jumps = append(c.Jumps, [2]uint64{h.at, h.to[slot]})
		}
		c.Was = append(c.Was, [2]uint64{h.at, word(now)})
	}
	c.Alone, c.Fits, c.Uses = s.only, s.fits, map[uint64][]uint64{}
	for _, r := range lead {
		uses := s.needs[r.At]
		if uses == nil {
			uses = []uint64{r.At}
		}
		c.Uses[r.At] = uses
		if h := s.gates.at[r.At]; h != nil {
			c.Uses[h.at], c.Uses[h.to[0]+h.pop], c.Uses[h.to[1]+h.pop] = uses, uses, uses
		}
		if f := s.replaced[r.At]; f != nil && f.next != nil && f.next.way != nil {
			for _, is := range f.next.way.is {
				c.Uses[is[0]] = uses
			}
		}
	}
	return c, nil
}

// own returns what to write in place of the jump to have the function's own code
// back. A debugger writes the byte it found there when a breakpoint goes, and one
// that it set after the jump can't always be told from the jump.
func (h *gate) own(now []byte, debugged bool) (code []byte, ok bool) {
	code = bytes.Clone(h.was)
	switch {
	case len(now) == 4:
		return code, !bytes.Equal(now, brk)
	case now[0] == entry.Breakpoint, h.pop == 0 && debugged:
		return nil, false
	case h.pop == 0:
		return code, true
	}
	jump := binary.LittleEndian.AppendUint32([]byte{0xe9}, uint32(h.to[0]-h.at-5))
	for i, b := range now {
		switch {
		case i == 3 && b == entry.Breakpoint && debugged:
			code[i] = b
		case i == 3 && b == entry.Breakpoint:
		case b != jump[i], b == entry.Breakpoint && debugged:
			return nil, false
		}
	}
	return code, true
}

// look returns which slot the jump must lead to, if it can replace what is there now.
func (h *gate) look(now []byte) (slot int, ok bool) {
	switch {
	case !h.set && bytes.Equal(now, h.was):
		return 0, true
	case h.set && len(now) == 4:
		return 0, !bytes.Equal(now, brk)
	case h.set:
		return 0, now[0] != entry.Breakpoint
	}
	broken := bytes.Clone(h.was)
	broken[3] = entry.Breakpoint
	return 1, h.pop != 0 && bytes.Equal(now, broken)
}
