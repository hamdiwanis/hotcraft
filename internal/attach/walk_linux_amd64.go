package attach

import (
	"encoding/binary"
	"errors"
	"io"
	"sort"
)

var le = binary.LittleEndian

// The registers by their DWARF numbers, for x86-64.
const (
	regSP = 7
	regPC = 16
)

type registers [17]uint64

var (
	errHandler = errors.New("it is in a signal handler")
	errLost    = errors.New("its calls can't be followed")
)

// A table finds the unwind information of a piece of code. The compiler makes
// it for exceptions, so it is right at every instruction.
type table struct {
	addr uint64 // of .eh_frame_hdr in the process
	list []byte // pairs of offsets: code and its record
}

func readTable(mem io.ReaderAt, addr uint64) (t table) {
	var h [12]byte
	if _, err := mem.ReadAt(h[:], int64(addr)); err != nil || h[0] != 1 || h[1]&0xf != 0xb || h[2] != 3 || h[3] != 0x3b {
		return t
	}
	n := int64(le.Uint32(h[8:]))
	if n > 1<<23 { // the largest programs have less than a million
		return t
	}
	list := make([]byte, 8*n)
	if _, err := mem.ReadAt(list, int64(addr)+12); err != nil {
		return t
	}
	return table{addr, list}
}

// find returns the address of the record for pc.
func (t table) find(pc uint64) uint64 {
	at := func(i, field int) uint64 { return t.addr + uint64(int64(int32(le.Uint32(t.list[8*i+field:])))) }
	n := sort.Search(len(t.list)/8, func(i int) bool { return at(i, 0) > pc })
	if n == 0 {
		return 0
	}
	return at(n-1, 4)
}

// A cursor reads a record. After its end it returns zeros.
type cursor struct {
	b    []byte
	addr uint64 // of b[0]
	bad  bool
}

func (c *cursor) take(n uint64) []byte {
	if n > uint64(len(c.b)) {
		c.b, c.bad = nil, true
		return make([]byte, 8)
	}
	b := c.b[:n]
	c.b, c.addr = c.b[n:], c.addr+n
	return b
}

func (c *cursor) u8() byte { return c.take(1)[0] }

func (c *cursor) uleb() (v uint64) {
	for shift := 0; ; shift += 7 {
		b := c.u8()
		v |= uint64(b&0x7f) << shift
		if b < 0x80 {
			return v
		}
	}
}

func (c *cursor) sleb() int64 {
	v := int64(0)
	for shift := 0; ; shift += 7 {
		b := c.u8()
		v |= int64(b&0x7f) << shift
		if b < 0x80 {
			if b&0x40 != 0 && shift+7 < 64 {
				v |= -1 << (shift + 7)
			}
			return v
		}
	}
}

// pointer reads an address in one of the encodings that compilers use.
func (c *cursor) pointer(enc byte) (v uint64) {
	base := uint64(0)
	if enc&0x70 == 0x10 {
		base = c.addr
	} else if enc&0x70 != 0 {
		c.bad = true
	}
	switch enc & 0xf {
	case 0, 4, 0xc:
		v = le.Uint64(c.take(8))
	case 3:
		v = uint64(le.Uint32(c.take(4)))
	case 0xb:
		v = uint64(int64(int32(le.Uint32(c.take(4)))))
	default:
		c.bad = true
	}
	return base + v
}

func record(mem io.ReaderAt, addr uint64) *cursor {
	var n [4]byte
	mem.ReadAt(n[:], int64(addr))
	size := le.Uint32(n[:])
	if size == 0 || size > 1<<20 {
		return &cursor{bad: true}
	}
	b := make([]byte, size)
	if _, err := mem.ReadAt(b, int64(addr)+4); err != nil {
		return &cursor{bad: true}
	}
	return &cursor{b: b, addr: addr + 4}
}

// deepest is how many rules a record may put aside. Compilers need one or two.
const deepest = 64

// A rule says where the caller's value of a register is.
type rule struct {
	kind byte
	n    int64
	expr []byte
}

const (
	same    = iota
	lost    // it has no value: this is where the calls began
	saved   // in memory, n bytes from the frame's address
	savedAt // in memory, where expr says
	offset  // it is the frame's address plus n
	other
)

type rules struct {
	frame uint64 // the register that the frame's address comes from
	off   int64
	expr  []byte // or how to work it out
	regs  [17]rule
}

// caller works out the registers of the function that called the one at pc.
// It returns false if there is none.
func caller(mem io.ReaderAt, t table, r *registers, pc uint64) (bool, error) {
	addr := t.find(pc)
	if addr == 0 {
		return false, errLost
	}
	f := record(mem, addr)
	at := f.addr
	c := record(mem, at-uint64(le.Uint32(f.take(4))))
	c.take(4)
	c.u8() // version
	var aug string
	for b := c.u8(); b != 0; b = c.u8() {
		aug += string(b)
	}
	code, data := c.uleb(), c.sleb()
	c.uleb() // the register of the return address
	enc := byte(0)
	if aug != "" {
		if aug[0] != 'z' {
			return false, errLost
		}
		c.uleb()
		for _, a := range aug[1:] {
			switch a {
			case 'R':
				enc = c.u8()
			case 'P':
				p := c.u8()
				c.pointer(p & 0xf)
			case 'L':
				c.u8()
			case 'S':
				return false, errHandler
			default:
				return false, errLost
			}
		}
	}
	from := f.pointer(enc)
	size := f.pointer(enc & 0xf)
	if aug != "" {
		f.take(f.uleb())
	}
	if c.bad || f.bad || pc < from || pc >= from+size {
		return false, errLost
	}

	var now, first rules
	var stack []rules
	loc := from
	for i, p := range []*cursor{c, f} {
		if i == 1 {
			first = now
		}
		for len(p.b) > 0 && loc <= pc {
			op := p.u8()
			low := uint64(op & 0x3f)
			set := func(reg uint64, r rule) {
				if reg < uint64(len(now.regs)) {
					now.regs[reg] = r
				}
			}
			switch op & 0xc0 {
			case 0x40:
				loc += low * code
				continue
			case 0x80:
				set(low, rule{kind: saved, n: int64(p.uleb()) * data})
				continue
			case 0xc0:
				if low < uint64(len(now.regs)) {
					now.regs[low] = first.regs[low]
				}
				continue
			}
			switch op {
			case 0x00:
			case 0x01:
				loc = p.pointer(enc)
			case 0x02:
				loc += uint64(p.u8()) * code
			case 0x03:
				loc += uint64(le.Uint16(p.take(2))) * code
			case 0x04:
				loc += uint64(le.Uint32(p.take(4))) * code
			case 0x05:
				set(p.uleb(), rule{kind: saved, n: int64(p.uleb()) * data})
			case 0x06:
				if reg := p.uleb(); reg < uint64(len(now.regs)) {
					now.regs[reg] = first.regs[reg]
				}
			case 0x07:
				set(p.uleb(), rule{kind: lost})
			case 0x08:
				set(p.uleb(), rule{kind: same})
			case 0x09:
				set(p.uleb(), rule{kind: other})
				p.uleb()
			case 0x0a:
				if len(stack) == deepest {
					return false, errLost
				}
				stack = append(stack, now)
			case 0x0b:
				if len(stack) == 0 {
					return false, errLost
				}
				now, stack = stack[len(stack)-1], stack[:len(stack)-1]
			case 0x0c:
				now.frame, now.off, now.expr = p.uleb(), int64(p.uleb()), nil
			case 0x0d:
				now.frame, now.expr = p.uleb(), nil
			case 0x0e:
				now.off = int64(p.uleb())
			case 0x0f:
				now.expr = p.take(p.uleb())
			case 0x10:
				set(p.uleb(), rule{kind: savedAt, expr: p.take(p.uleb())})
			case 0x16:
				set(p.uleb(), rule{kind: other})
				p.take(p.uleb())
			case 0x11:
				set(p.uleb(), rule{kind: saved, n: p.sleb() * data})
			case 0x12:
				now.frame, now.off, now.expr = p.uleb(), p.sleb()*data, nil
			case 0x13:
				now.off = p.sleb() * data
			case 0x14:
				set(p.uleb(), rule{kind: offset, n: int64(p.uleb()) * data})
			case 0x15:
				set(p.uleb(), rule{kind: offset, n: p.sleb() * data})
			case 0x2e:
				p.uleb()
			default:
				return false, errLost
			}
		}
		if p.bad {
			return false, errLost
		}
	}

	var frame uint64
	if now.expr != nil {
		v, ok := evaluate(mem, now.expr, r)
		if !ok {
			return false, errLost
		}
		frame = v
	} else if now.frame < uint64(len(r)) {
		frame = r[now.frame] + uint64(now.off)
	}
	if now.regs[regPC].kind == lost {
		return false, nil
	}
	out := *r
	out[regSP] = frame
	for i, u := range now.regs {
		switch u.kind {
		case saved, savedAt:
			at, ok := frame+uint64(u.n), true
			if u.kind == savedAt {
				at, ok = evaluate(mem, u.expr, r, frame)
			}
			var b [8]byte
			if _, err := mem.ReadAt(b[:], int64(at)); err != nil || !ok {
				return false, errLost
			}
			out[i] = le.Uint64(b[:])
		case offset:
			out[i] = frame + uint64(u.n)
		case other:
			return false, errLost
		}
	}
	if now.regs[regPC].kind != saved || out[regSP] <= r[regSP] {
		return false, errLost
	}
	*r = out
	return r[regPC] != 0, nil
}

// evaluate works out an expression, which starts with s. Linkers use one for
// the stubs that call into libraries, compilers for functions that align the
// stack, such as those with AVX.
func evaluate(mem io.ReaderAt, expr []byte, r *registers, s ...uint64) (uint64, bool) {
	c := &cursor{b: expr}
	for len(c.b) > 0 {
		switch op := c.u8(); {
		case op >= 0x30 && op <= 0x4f:
			s = append(s, uint64(op-0x30))
		case op >= 0x70 && int(op-0x70) < len(r):
			s = append(s, r[op-0x70]+uint64(c.sleb()))
		case op == 0x06 && len(s) > 0:
			var b [8]byte
			if _, err := mem.ReadAt(b[:], int64(s[len(s)-1])); err != nil {
				return 0, false
			}
			s[len(s)-1] = le.Uint64(b[:])
		case len(s) < 2:
			return 0, false
		default:
			a, b := s[len(s)-2], s[len(s)-1]
			switch op {
			case 0x1a:
				a &= b
			case 0x22:
				a += b
			case 0x24:
				a <<= b
			case 0x2a:
				if int64(a) >= int64(b) {
					a = 1
				} else {
					a = 0
				}
			default:
				return 0, false
			}
			s = append(s[:len(s)-2], a)
		}
	}
	if len(s) == 0 || c.bad {
		return 0, false
	}
	return s[len(s)-1], true
}
