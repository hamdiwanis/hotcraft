package session

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/entry"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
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
	ready   map[uint64]bool   // pages of slots
	blocks  map[uint64]bool   // memory that a distance of breakpoints leads to
	mirrors map[uint64]uint64 // the slots in blocks, and where the jump to each ends

	open, told [][2]string // functions and lines that a debugger had better leave alone
	source     *obj.File   // what lines is of
	lines      map[uint64]obj.Line
}

const (
	slotSize  = 8
	window    = 1 << 24            // what the lower 3 bytes of a distance reach
	backwards = 1<<32 - 0xcccccccc // how far back a distance of breakpoints leads
	block     = 1 << 16
	highest   = 0x3f // the last byte of a distance, in reach of all that the program reaches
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
		h.at, h.taken, h.ready, h.blocks, h.mirrors = map[uint64]*gate{}, map[uint64]bool{}, map[uint64]bool{}, map[uint64]bool{}, map[uint64]uint64{}
	} else if h := h.at[r.At]; h != nil {
		return h, nil
	}
	h, prefixes := &gate{name: r.Name, at: r.At}, 0
	if m.prog.JumpSize == 4 {
		if was := m.prog.Read(r.At, 4); bytes.Equal(code[:4], brk) && len(was) == 4 {
			copy(code, was)
		} else if bytes.Equal(code[:4], brk) && len(r.Old) >= 4 {
			copy(code, r.Old[:4])
		}
	} else {
		entry.Heal(code, r.Old)
		place := entry.Place(code)
		line := func(off int) (string, bool) { return s.lineAt(m, r, code, place, off) }
		hidden := func(n int) bool {
			_, begins := line(place + 4 + n)
			return !begins && (n == 0 || place+5+n <= len(code) && m.prog.Free(cmp.Or(r.From, r.Source), r.Name, r.At, place, place+5+n))
		}
		switch {
		case place > 0 && reaches(m.rooms.region, r.At):
			h.at += uint64(place)
			h.pop = 1
			third := code[place+3]
			var err error
			if !hidden(0) && hidden(1) {
				if h.to, err = s.slots(m, h.at, third, 1); err == nil {
					prefixes = 1
				}
			}
			if prefixes == 0 {
				if h.to, err = s.slots(m, h.at, third, 0); err != nil {
					return nil, err
				}
			}
		case entry.Into(code, 1, 5):
			return nil, errLoop
		default:
			place = 0
			h.to[0], prefixes = s.mirror(m, h.at, func() int {
				inside := func(n int) bool { return !entry.Begins(code, 0, 4+n) && hidden(n) }
				for _, safe := range []func(int) bool{inside, hidden} {
					for n := range 3 {
						if safe(n) {
							return n
						}
					}
				}
				return 0
			})
			h.to[1] = h.to[0]
		}
		for off := range open(h.at, h.to[0], prefixes) {
			if l, begins := line(place + off); begins {
				s.gates.expose(r.Name, l)
			}
		}
	}
	h.was = bytes.Clone(code[h.at-r.At:][:int(m.prog.JumpSize)+prefixes])
	s.gates.at[r.At] = h
	return h, nil
}

// slots returns what a jump reaches with third and with a breakpoint in its byte 3. If it has a
// prefix, byte 4 is always a breakpoint.
func (s *Session) slots(m *module, at uint64, third byte, prefixes int) ([2]uint64, error) {
	h := &s.gates
	out, ok := h.free(m.rooms.region, at+5+uint64(prefixes), third, prefixes)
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

// mirror returns a slot that a jump reaches with breakpoints in all bytes of its distance, or else
// in all but the last. Then it has the prefixes that choose returns. It returns 0 if there is no
// such memory, or if it is too far from the new code. Rooms that come later will be in its reach.
func (s *Session) mirror(m *module, at uint64, choose func() int) (to uint64, prefixes int) {
	const breaks = 0xcccccc
	if to = at + 5 - backwards; s.reflect(m, at+5, to) {
		return to, 0
	}
	prefixes = choose()
	end := at + 5 + uint64(prefixes)
	for high := uint64(highest); high > 0; high-- {
		if to = end + high<<24 + breaks; s.reflect(m, end, to) {
			return to, prefixes
		}
	}
	return 0, 0
}

// open yields the bytes of a jump that can't become a breakpoint.
func open(at, to uint64, prefixes int) iter.Seq[int] {
	from, end := 4+prefixes, 5+prefixes
	switch to {
	case at + 5 - backwards:
		end = from
	case 0:
		from = 1
	}
	return func(yield func(int) bool) {
		for i := from; i < end && yield(i); i++ {
		}
	}
}

// lineAt returns the line that begins at an offset of the program's own code, and whether one
// does or it can't tell. The jump will be at from.
func (s *Session) lineAt(m *module, r link.Redirect, code []byte, from, off int) (string, bool) {
	if r.Size > 0 {
		code = code[:min(len(code), int(r.Size))]
	}
	if !entry.Begins(code, from, off) {
		return "", false
	}
	h := &s.gates
	f := m.prog.Objects[cmp.Or(r.From, r.Source)]
	if f == nil {
		return "", true
	}
	if h.source != f {
		h.source = f
		h.lines, _ = f.Lines()
	}
	d := f.Defs[r.Name]
	if h.lines == nil || d == nil || d.Atom == nil || d.Off != 0 || d.Atom.Size != uint64(len(code)) {
		return "", true
	}
	l, ok := h.lines[d.Atom.Addr+uint64(off)]
	if !ok {
		return "", false
	}
	return l.String(), true
}

// expose keeps a line for exposed. It is told once.
func (h *gates) expose(name, line string) {
	if e := [2]string{name, line}; !slices.Contains(h.told, e) {
		h.told, h.open = append(h.told, e), append(h.open, e)
	}
}

// exposed says where a debugger's breakpoint can still make a jump lead anywhere.
func (h *gates) exposed() []string {
	h.source, h.lines = nil, nil
	if len(h.open) == 0 {
		return nil
	}
	var names []string
	at := map[string]string{}
	for _, e := range h.open {
		if at[e[0]] == "" && !slices.Contains(names, e[0]) {
			names = append(names, e[0])
		}
		if e[1] != "" {
			at[e[0]] += ", " + e[1]
		}
	}
	h.open = nil
	const most = 5
	out := demangle(names[:min(len(names), most)])
	for i := range out {
		if l := at[names[i]]; l != "" {
			out[i] += " (" + l[2:] + ")"
		}
	}
	list := strings.Join(out, ", ")
	if n := len(names) - most; n > 0 {
		list += fmt.Sprintf(" and %d more", n)
	}
	return []string{"don't set a breakpoint on old lines of " + list + ": the program could crash"}
}

func (s *Session) reflect(m *module, end, to uint64) bool {
	h := &s.gates
	for _, r := range append(slices.Clone(m.rooms.all), m.rooms.spare) {
		for _, code := range []uint64{r.code, r.codeEnd} {
			if far := int64(code - to - 5); !r.empty() && far != int64(int32(far)) {
				return false
			}
		}
	}
	for at := to - 4; at <= to+4; at++ {
		if other, ok := h.mirrors[at]; ok && other != end {
			return false
		}
	}
	for at := to &^ (block - 1); at < to+slotSize; at += block {
		if !h.blocks[at] && s.Conn.Map(at, block) != nil {
			return false
		}
		h.blocks[at] = true
	}
	h.mirrors[to] = end
	m.rooms.slots = m.rooms.slots.with(span{to, to + slotSize})
	return true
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
	maps.DeleteFunc(h.mirrors, func(_, end uint64) bool { return free && inside(end-1) })
}

func (h *gates) free(region, end uint64, was byte, prefixes int) ([2]uint64, bool) {
	base := end + (region-end+window-1)&^(window-1)
	third := 16
	if prefixes == 1 {
		base += entry.Breakpoint << 16
		third = 8
	}
	for low := -base % slotSize; low < 1<<third; low += slotSize {
		out := [2]uint64{base + uint64(was)<<third + low, base + entry.Breakpoint<<third + low}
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
		c, err := s.jumps(pairs, back, debugged)
		if err != nil {
			return 0, err
		}
		if s.pauser != nil {
			s.fallback = ""
		}
		d, err := s.rewrite(c, old, empty...)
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

// rewrite changes the program's code. See agent.Conn.Redirect.
func (s *Session) rewrite(c agent.Code, old *agent.Avoid, empty ...pause.Code) (time.Duration, error) {
	if why := s.hides(); why != "" && old != nil {
		return 0, fmt.Errorf("%w: %s", agent.ErrStacks, why)
	} else if why != "" && len(empty) > 0 {
		return 0, &link.Restart{Reasons: []string{"the change needs a moment when none of the changed functions run, and hcc can't see which ones do: " + why}}
	}
	d, err := s.Conn.Redirect(c, s.exe.prog.JumpSize, s.pauser, &s.fallback, old, empty...)
	if shared := new(agent.Sharing); errors.As(err, &shared) {
		return 0, &link.Restart{Reasons: []string{shared.Error()}}
	}
	return d, err
}

// jumps returns the jumps to write, and what must still be there when they are.
func (s *Session) jumps(pairs [][2]uint64, back []link.Redirect, debugged bool) (c agent.Code, err error) {
	lead := slices.Clone(back)
	for _, p := range pairs {
		lead = append(lead, link.Redirect{At: p[0]})
	}
	if c.Back, c.Was, err = s.undo(lead, debugged); err != nil {
		return c, err
	}
	for _, r := range back {
		h := s.gates.at[r.At]
		now, err := s.Conn.Read(h.at, h.size())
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
		now, err := s.Conn.Read(h.at, h.size())
		if err != nil {
			return c, err
		}
		slot, ok := h.look(now)
		if !ok {
			return c, &Debugger{fmt.Sprintf("a debugger has a breakpoint at the start of %s; delete it and save again", demangle([]string{h.name})[0])}
		}
		if slotted {
			c.Jumps = append(c.Jumps, [2]uint64{h.at, h.lead(slot)})
		}
		c.Was = append(c.Was, [2]uint64{h.at, word(now)})
	}
	c.Alone, c.Looked, c.Fits, c.Uses = s.only, s.looked, s.fits, map[uint64][]uint64{}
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

func (h *gate) size() uint64 { return uint64(len(h.was)) }

// lead is for agent.Code. Only a jump to a slot can have a prefix.
func (h *gate) lead(slot int) uint64 { return agent.Prefixed(h.to[slot], len(h.was)-5) }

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
	jump := binary.LittleEndian.AppendUint64(nil, jumpCode(h.at, h.lead(0), 5))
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
