package pause

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"slices"
	"time"
)

// Libraries don't keep frame pointers, but the tables for C++ exceptions say
// where each function's caller is (DWARF's call frame information).

var errNoTable = errors.New("no unwind table")

// errThrows means that a thread is in a function that ends a throw. It writes the
// registers of the function that catches over those that it saved, moves the stack
// pointer there and jumps. Until then, neither tells the truth.
var errThrows = errors.New("the unwind tables don't describe the end of a throw")

// Longest is how long hcc follows the calls of a program that stands still.
// Real programs take milliseconds. Damaged tables could take minutes.
const Longest = 2 * time.Second

var ErrLong = errors.New("it takes too long to follow the program's calls: its unwind tables are damaged or very large")

// frame is what is known about one call: registers by their DWARF number.
type frame struct {
	thread uint64
	pc     uint64
	reg    [33]uint64
	inner  bool   // pc is where the thread is, not a return address
	own    uint64 // where the thread keeps its own data, or 0
	saved  []slot // where the call below keeps registers of this one
	back   byte   // the kind of rule that pc comes from
	rough  bool   // the stack pointer may be higher than that
}

type slot struct {
	reg int
	at  uint64
}

type region struct {
	span
	off    uint64
	path   string
	closed bool // nothing may be read there
}

type unwinder struct {
	mem     io.ReaderAt // the process, with the stack as it was
	regions []region
	tables  map[uint64]span // by the start of a program or library: its search table
	loaded  []Frame
	until   time.Time // when to give up. The first step sets it
}

func (u *unwinder) u64(at uint64) (uint64, error) {
	var b [8]byte
	_, err := u.mem.ReadAt(b[:], int64(at))
	return binary.LittleEndian.Uint64(b[:]), err
}

// table finds the search table of the program or library that has pc.
func (u *unwinder) table(pc uint64) (span, error) {
	i := slices.IndexFunc(u.regions, func(r region) bool { return pc >= r.from && pc < r.to })
	if i < 0 || u.regions[i].path == "" {
		return span{}, errNoTable
	}
	start := i
	for u.regions[start].off != 0 {
		if start--; start < 0 {
			return span{}, errNoTable
		}
	}
	// All parts of a file that is smaller than a page can begin at 0.
	for start > 0 && u.regions[start-1].off == 0 && u.regions[start-1].path == u.regions[start].path {
		start--
	}
	if u.regions[start].path != u.regions[i].path {
		return span{}, errNoTable
	}
	base := u.regions[start].from
	if t, ok := u.tables[base]; ok {
		if t.from == 0 {
			return t, errNoTable
		}
		return t, nil
	}
	u.tables[base] = span{}
	head := make([]byte, 64)
	if _, err := u.mem.ReadAt(head, int64(base)); err != nil || string(head[:4]) != "\x7fELF" {
		return span{}, errNoTable
	}
	le := binary.LittleEndian
	segments := make([]byte, 56*int(le.Uint16(head[56:])))
	if _, err := u.mem.ReadAt(segments, int64(base+le.Uint64(head[32:]))); err != nil {
		return span{}, errNoTable
	}
	const load, ehFrame = 1, 0x6474e550
	var bias uint64
	var t span
	for s := segments; len(s) > 0; s = s[56:] {
		kind, off, addr, size := le.Uint32(s), le.Uint64(s[8:]), le.Uint64(s[16:]), le.Uint64(s[40:])
		if kind == load && off == 0 {
			bias = base - addr
		} else if kind == ehFrame {
			t = span{addr, addr + size}
		}
	}
	if t.from == 0 {
		return span{}, errNoTable
	}
	t = span{t.from + bias, t.to + bias}
	u.tables[base] = t
	return t, nil
}

// record finds the unwind record of the function at pc.
func (u *unwinder) record(pc uint64) (uint64, error) {
	for _, f := range u.loaded {
		if pc >= f.From && pc < f.To {
			return f.Record, nil
		}
	}
	t, err := u.table(pc)
	if err != nil {
		return 0, err
	}
	return u.search(t.from, pc)
}

// search looks a function up in a search table.
func (u *unwinder) search(table, pc uint64) (uint64, error) {
	c := cursor{u: u, at: table}
	c.byte()
	encoded := [3]byte{c.byte(), c.byte(), c.byte()}
	c.pointer(encoded[0])
	n := c.pointer(encoded[1])
	if c.err != nil || encoded[2] != 0x3b { // 4 bytes, relative to the table
		return 0, errNoTable
	}
	entry := func(i uint64) (from, record uint64) {
		v, err := u.u64(c.at + i*8)
		c.err = errors.Join(c.err, err)
		return table + uint64(int64(int32(v))), table + uint64(int64(v)>>32)
	}
	lo, hi := uint64(0), n
	for lo < hi && c.err == nil {
		if mid := (lo + hi) / 2; mid < n {
			if from, _ := entry(mid); from <= pc {
				lo = mid + 1
			} else {
				hi = mid
			}
		}
	}
	if lo == 0 || c.err != nil {
		return 0, errNoTable
	}
	_, r := entry(lo - 1)
	return r, c.err
}

// cursor reads the values that the tables are made of.
type cursor struct {
	u       *unwinder
	at, end uint64
	room    []byte // what is before end, or nil if that isn't known
	err     error
}

func (c *cursor) int(n int) uint64 {
	var b [8]byte
	if c.err == nil && c.room == nil {
		_, c.err = c.u.mem.ReadAt(b[:n], int64(c.at))
	} else if c.err == nil && uint64(n) <= c.end-c.at {
		copy(b[:n], c.room[uint64(len(c.room))-(c.end-c.at):])
	} else if c.err == nil {
		c.err = errNoTable
	}
	c.at += uint64(n)
	return binary.LittleEndian.Uint64(b[:])
}

func (c *cursor) byte() byte { return byte(c.int(1)) }

func (c *cursor) leb() (v uint64, bits uint) {
	for {
		b := c.byte()
		v |= uint64(b&0x7f) << bits
		if bits += 7; b < 0x80 || bits > 63 {
			if b&0x40 == 0 {
				bits = 64 // not negative
			}
			return v, bits
		}
	}
}

func (c *cursor) uleb() uint64 {
	v, _ := c.leb()
	return v
}

func (c *cursor) sleb() int64 {
	v, bits := c.leb()
	if bits < 64 {
		v |= ^uint64(0) << bits
	}
	return int64(v)
}

// pointer reads an address in one of the ways of DW_EH_PE.
func (c *cursor) pointer(encoding byte) uint64 {
	at := c.at
	var v uint64
	switch encoding & 0x0f {
	case 0, 4, 0xc:
		v = c.int(8)
	case 1:
		v = c.uleb()
	case 9:
		v = uint64(c.sleb())
	case 2:
		v = c.int(2)
	case 3:
		v = c.int(4)
	case 0xa:
		v = uint64(int16(c.int(2)))
	case 0xb:
		v = uint64(int32(c.int(4)))
	default:
		c.err = errNoTable
	}
	switch encoding & 0x70 {
	case 0:
	case 0x10:
		v += at
	default:
		c.err = errNoTable
	}
	return v
}

func (c *cursor) block() *cursor {
	n := c.uleb()
	if n > c.end-c.at {
		c.err = errNoTable
	}
	if c.err != nil {
		return &cursor{err: c.err}
	}
	b := &cursor{u: c.u, at: c.at, end: c.at + n, room: c.room[:uint64(len(c.room))-(c.end-c.at)+n]}
	c.at += n
	return b
}

// open reads a whole record, which begins with its size.
func (u *unwinder) open(at uint64) cursor {
	c := cursor{u: u, at: at}
	n := c.int(4)
	if n == 0 || n > 1<<20 {
		c.err = errNoTable
		return c
	}
	c.room = make([]byte, n)
	_, c.err = u.mem.ReadAt(c.room, int64(c.at))
	c.end = c.at + n
	return c
}

type rule struct {
	kind byte
	reg  uint64
	off  int64
	expr *cursor
}

const (
	same = iota
	undefined
	saved      // at the frame's address + off
	isOffset   // the frame's address + off
	inRegister // in reg
	savedAt    // at the address that expr gives
	isValue    // what expr gives
)

type row struct {
	frame rule // where the caller's stack begins: reg + off, or expr
	regs  [33]rule
	saves *[2]bool // whether it ever saves registers 0 and 1
}

// throws reports whether a function saves the two registers that an exception is
// passed in. Only those that end a throw do, and the return from a signal.
func (w row) throws(d cursor, from, code uint64, data int64, encoding byte) bool {
	at := len(d.room) - int(d.end-d.at)
	if d.err != nil || at < 0 || bytes.IndexByte(d.room[at:], 0x80) < 0 || bytes.IndexByte(d.room[at:], 0x81) < 0 {
		return false
	}
	first := w
	w.saves = new([2]bool)
	w.run(&d, &first, from, ^uint64(0), code, data, encoding)
	return w.saves[0] && w.saves[1]
}

// caller returns the call that f is in. ok is false if there is none.
func (u *unwinder) caller(f *frame) (up frame, ok bool, err error) {
	if !f.inner {
		// The call may be the last thing in its function.
		if up, ok, err = u.callerAt(f, f.pc-1); err != errNoTable {
			return up, ok, err
		}
		// A coroutine returns to the start of a function that never called it.
	}
	if up, ok, err = u.callerAt(f, f.pc); err == errNoTable && !f.inner {
		if before, is := beforeSignal(f, u.mem); is {
			return before, true, nil
		}
	}
	return up, ok, err
}

func (u *unwinder) callerAt(f *frame, pc uint64) (up frame, ok bool, err error) {
	record, err := u.record(pc)
	if err != nil {
		return up, false, err
	}
	return u.step(f, pc, record)
}

// step follows one call by the record of the function at pc.
func (u *unwinder) step(f *frame, pc, record uint64) (up frame, ok bool, err error) {
	if now := time.Now(); u.until.IsZero() {
		u.until = now.Add(Longest)
	} else if now.After(u.until) {
		return up, false, ErrLong
	}
	d := u.open(record)
	general := d.at
	c := u.open(general - d.int(4))
	c.int(4)
	version := c.byte()
	var augmentation []byte
	for b := c.byte(); b != 0 && c.err == nil; b = c.byte() {
		augmentation = append(augmentation, b)
	}
	if version == 4 {
		c.int(2)
	}
	code, data := c.uleb(), c.sleb()
	ra := uint64(0)
	if version == 1 {
		ra = uint64(c.byte())
	} else {
		ra = c.uleb()
	}
	encoding, signal := byte(0), false
	if len(augmentation) > 0 && augmentation[0] == 'z' {
		extra := c.block()
		for _, a := range augmentation[1:] {
			switch a {
			case 'R':
				encoding = extra.byte()
			case 'L':
				extra.byte()
			case 'P':
				e := extra.byte()
				extra.pointer(e & 0x0f)
			case 'S':
				signal = true
			case 'B', 'G': // arm64: how return addresses are signed, and tagged memory
			default:
				return up, false, errNoTable
			}
		}
		if extra.err != nil {
			return up, false, extra.err
		}
	} else if len(augmentation) > 0 {
		return up, false, errNoTable
	}
	from := d.pointer(encoding)
	size := d.pointer(encoding & 0x0f)
	if len(augmentation) > 0 {
		d.block()
	}
	if c.err != nil || d.err != nil || pc < from || pc >= from+size || ra >= 33 {
		return up, false, errNoTable
	}

	up.inner = signal
	var now, first row
	if err := now.run(&c, nil, from, ^uint64(0), code, data, encoding); err != nil {
		return up, false, err
	}
	if first = now; !signal && now.throws(d, from, code, data, encoding) {
		return up, false, errThrows
	}
	if err := now.run(&d, &first, from, pc, code, data, encoding); err != nil {
		return up, false, err
	}

	var stack uint64
	if r := now.frame; f.rough && (r.kind == isValue || r.reg == stackReg) {
		return up, false, errNoTable
	} else if r.kind == isValue {
		stack, err = r.expr.eval(f, nil)
	} else {
		stack = f.reg[r.reg] + uint64(r.off)
	}
	if err != nil {
		return up, false, err
	}
	up = frame{reg: f.reg, inner: signal, back: now.regs[ra].kind}
	up.reg[stackReg] = stack
	for i, r := range now.regs {
		var v uint64
		var err error
		switch r.kind {
		case same, undefined:
			continue
		case saved:
			at := stack + uint64(r.off)
			if v, err = u.u64(at); uint64(i) != ra {
				up.saved = append(up.saved, slot{i, at})
			}
		case isOffset:
			v = stack + uint64(r.off)
		case inRegister:
			v = f.reg[r.reg]
		case savedAt:
			if v, err = r.expr.eval(f, &stack); err == nil {
				v, err = u.u64(v)
			}
		case isValue:
			v, err = r.expr.eval(f, &stack)
		}
		if err != nil {
			return up, false, err
		}
		up.reg[i] = v
	}
	up.pc = up.reg[ra] & addressBits
	return up, up.back != undefined && up.pc != 0, nil
}

// deepest is how many rows a record may put aside. Compilers need one or two.
const deepest = 64

// run follows the instructions that describe a function's frame, up to pc.
func (w *row) run(c *cursor, first *row, at, pc, code uint64, data int64, encoding byte) error {
	var kept []row
	set := func(reg uint64, r rule) {
		if reg < uint64(len(w.regs)) {
			w.regs[reg] = r
		}
		if reg < 2 && r.kind == saved && w.saves != nil {
			w.saves[reg] = true
		}
	}
	restore := func(reg uint64) {
		if first != nil && reg < uint64(len(w.regs)) {
			w.regs[reg] = first.regs[reg]
		}
	}
	reg := func() uint64 {
		n := c.uleb()
		if n >= registerCount && c.err == nil {
			c.err = errNoTable
		}
		return n
	}
	for c.at < c.end && at <= pc && c.err == nil {
		op := c.byte()
		low := uint64(op & 0x3f)
		switch {
		case op>>6 == 1:
			at += low * code
			continue
		case op>>6 == 2:
			set(low, rule{kind: saved, off: int64(c.uleb()) * data})
			continue
		case op>>6 == 3:
			restore(low)
			continue
		}
		switch op {
		case 0:
		case 1:
			at = c.pointer(encoding)
		case 2:
			at += c.int(1) * code
		case 3:
			at += c.int(2) * code
		case 4:
			at += c.int(4) * code
		case 5:
			set(c.uleb(), rule{kind: saved, off: int64(c.uleb()) * data})
		case 6:
			restore(c.uleb())
		case 7:
			set(c.uleb(), rule{kind: undefined})
		case 8:
			set(c.uleb(), rule{})
		case 9:
			set(c.uleb(), rule{kind: inRegister, reg: reg()})
		case 0xa:
			if len(kept) == deepest {
				return errNoTable
			}
			kept = append(kept, *w)
		case 0xb:
			if len(kept) == 0 {
				return errNoTable
			}
			*w, kept = kept[len(kept)-1], kept[:len(kept)-1]
		case 0xc:
			w.frame = rule{reg: reg(), off: int64(c.uleb())}
		case 0xd:
			w.frame.kind, w.frame.reg = same, reg()
		case 0xe:
			w.frame.off = int64(c.uleb())
		case 0xf:
			w.frame = rule{kind: isValue, expr: c.block()}
		case 0x10:
			set(c.uleb(), rule{kind: savedAt, expr: c.block()})
		case 0x11:
			set(c.uleb(), rule{kind: saved, off: c.sleb() * data})
		case 0x12:
			w.frame = rule{reg: reg(), off: c.sleb() * data}
		case 0x13:
			w.frame.off = c.sleb() * data
		case 0x14:
			set(c.uleb(), rule{kind: isOffset, off: int64(c.uleb()) * data})
		case 0x15:
			set(c.uleb(), rule{kind: isOffset, off: c.sleb() * data})
		case 0x16:
			set(c.uleb(), rule{kind: isValue, expr: c.block()})
		case 0x2d: // arm64: the return address is signed from here on
		case 0x2e:
			c.uleb()
		default:
			return errNoTable
		}
	}
	return c.err
}

// eval works out an expression. start is on its stack at the beginning.
func (c cursor) eval(f *frame, start *uint64) (uint64, error) {
	var s []uint64
	if start != nil {
		s = append(s, *start)
	}
	for c.at < c.end && c.err == nil {
		op := c.byte()
		pair := func(f func(a, b uint64) uint64) {
			if n := len(s); n < 2 {
				c.err = errNoTable
			} else {
				s = append(s[:n-2], f(s[n-2], s[n-1]))
			}
		}
		switch {
		case op >= 0x30 && op <= 0x4f:
			s = append(s, uint64(op-0x30))
		case op >= 0x70 && (op-0x70 < registerCount || op-0x70 == pcReg):
			v := f.reg[op-0x70]
			if op-0x70 == pcReg {
				v = f.pc
			}
			s = append(s, v+uint64(c.sleb()))
		case op == 0x06 && len(s) > 0:
			s[len(s)-1], c.err = c.u.u64(s[len(s)-1])
		case op == 0x08:
			s = append(s, c.int(1))
		case op == 0x09:
			s = append(s, uint64(int8(c.int(1))))
		case op == 0x0a:
			s = append(s, c.int(2))
		case op == 0x0b:
			s = append(s, uint64(int16(c.int(2))))
		case op == 0x1a:
			pair(func(a, b uint64) uint64 { return a & b })
		case op == 0x1c:
			pair(func(a, b uint64) uint64 { return a - b })
		case op == 0x22:
			pair(func(a, b uint64) uint64 { return a + b })
		case op == 0x23 && len(s) > 0:
			s[len(s)-1] += c.uleb()
		case op == 0x24:
			pair(func(a, b uint64) uint64 { return a << b })
		case op == 0x2a:
			pair(func(a, b uint64) uint64 {
				if int64(a) >= int64(b) {
					return 1
				}
				return 0
			})
		default:
			return 0, errNoTable
		}
	}
	if c.err != nil || len(s) == 0 {
		return 0, errors.Join(errNoTable, c.err)
	}
	return s[len(s)-1], nil
}
