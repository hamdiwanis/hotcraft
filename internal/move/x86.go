package move

import (
	"encoding/binary"
	"errors"
)

var le = binary.LittleEndian

const (
	rax, rcx, rdx, rbx, rsp, rbp, rsi, rdi, r10 = 0, 1, 2, 3, 4, 5, 6, 7, 10
)

func gpr(r int) regs { return regs{g: 1 << r} }
func xmm(r int) regs { return regs{v: 1 << r} }

// x87 stands for the whole stack of x87 registers.
var x87 = regs{v: 1 << 63}

var flagReg = regs{g: flags}

// volatile are the registers that a call may change.
var volatile86 = regs{g: 1<<rax | 1<<rcx | 1<<rdx | 1<<rsi | 1<<rdi | 0xf<<8 | flags, v: 0xffffffff}

var errDecode = errors.New("unknown instruction")

// The operands after the opcode, by opcode.
const (
	none  = 0
	modrm = 1 << iota
	imm8
	immz // 4 bytes, or 2 with a 16-bit operand
	rel8
	rel32
	special // handled by hand
	invalid
)

var oneByte = func() (t [256]uint16) {
	for op := 0; op < 0x40; op++ {
		t[op] = [8]uint16{modrm, modrm, modrm, modrm, imm8, immz, invalid, invalid}[op&7]
	}
	for op := 0x70; op < 0x80; op++ {
		t[op] = rel8
	}
	for op := 0x80; op < 0x90; op++ {
		t[op] = modrm
	}
	for op := 0xb0; op < 0xb8; op++ {
		t[op] = imm8
	}
	for op := 0xb8; op < 0xc0; op++ {
		t[op] = special
	}
	for op := 0xd8; op < 0xe0; op++ {
		t[op] = modrm
	}
	for op, v := range map[int]uint16{
		0x60: invalid, 0x61: invalid, 0x62: invalid, 0x63: modrm,
		0x68: immz, 0x69: modrm | immz, 0x6a: imm8, 0x6b: modrm | imm8,
		0x80: modrm | imm8, 0x81: modrm | immz, 0x82: invalid, 0x83: modrm | imm8,
		0x9a: invalid, 0xa0: special, 0xa1: special, 0xa2: special, 0xa3: special, 0xa8: imm8, 0xa9: immz,
		0xc0: modrm | imm8, 0xc1: modrm | imm8, 0xc2: special, 0xc6: modrm | imm8, 0xc7: modrm | immz, 0xc8: special, 0xca: special,
		0xcd: imm8, 0xce: invalid, 0xd0: modrm, 0xd1: modrm, 0xd2: modrm, 0xd3: modrm, 0xd4: invalid, 0xd5: invalid, 0xd6: invalid,
		0xe0: rel8, 0xe1: rel8, 0xe2: rel8, 0xe3: rel8, 0xe4: imm8, 0xe5: imm8, 0xe6: imm8, 0xe7: imm8,
		0xe8: rel32, 0xe9: rel32, 0xea: invalid, 0xeb: rel8, 0xf6: modrm, 0xf7: modrm, 0xfe: modrm, 0xff: modrm,
	} {
		t[op] = v
	}
	return t
}()

var twoByte = func() (t [256]uint16) {
	for op := range t {
		t[op] = modrm
	}
	for op := 0x80; op < 0x90; op++ {
		t[op] = rel32
	}
	for op := 0xc8; op < 0xd0; op++ {
		t[op] = none
	}
	for _, op := range []int{0x05, 0x06, 0x07, 0x08, 0x09, 0x0b, 0x30, 0x31, 0x32, 0x33, 0x34, 0x35, 0x37, 0x77, 0xa0, 0xa1, 0xa2, 0xa8, 0xa9, 0xaa} {
		t[op] = none
	}
	for _, op := range []int{0x70, 0x71, 0x72, 0x73, 0xa4, 0xac, 0xba, 0xc2, 0xc4, 0xc5, 0xc6} {
		t[op] = modrm | imm8
	}
	for _, op := range []int{0x04, 0x0a, 0x0c, 0x0e, 0x0f, 0x24, 0x25, 0x26, 0x27, 0x36, 0x39, 0x3b, 0x3c, 0x3d, 0x3e, 0x3f, 0xa6, 0xa7} {
		t[op] = invalid
	}
	return t
}()

// decoded holds the parts of an x86-64 instruction.
type decoded struct {
	*ins
	rex, pre  byte // pre: the last of 66, f2, f3; 0 if none
	wide16    bool
	rep, lock bool
	space     int // the opcode map: 0, 1 (0f), 2 (0f 38), 3 (0f 3a)
	vex       bool
	whole     int64 // the size of a vector
	vvvv      int
	op        byte
	mod, reg  int
	rm        int  // the register, if mod is 3
	mem       regs // registers in the address
	imm       int64
}

func decodeX86(b []byte, off int) (ins, error) {
	in := ins{off: off, to: -1}
	d := decoded{ins: &in}
	err := d.decode(b[off:])
	return in, err
}

func (d *decoded) decode(b []byte) error {
	p, seg := 0, byte(0)
	get := func(n int) []byte {
		if p+n > len(b) {
			return nil
		}
		p += n
		return b[p-n : p]
	}
	for {
		c := get(1)
		if c == nil {
			return errDecode
		}
		switch c[0] {
		case 0x66:
			d.wide16 = true
			if d.pre == 0 {
				d.pre = 0x66
			}
			continue
		case 0xf2, 0xf3:
			d.pre, d.rep = c[0], true
			continue
		case 0xf0:
			d.lock = true
			continue
		case 0x2e, 0x36, 0x3e, 0x26:
			continue
		case 0x64, 0x65:
			seg = c[0]
			continue
		case 0x67:
			return errDecode // 32-bit addresses
		}
		if c[0]&0xf0 == 0x40 {
			d.rex = c[0]
			if c = get(1); c == nil {
				return errDecode
			}
		}
		d.op = c[0]
		break
	}
	kind := oneByte[d.op]
	evex, plain, high := false, false, 0
	d.whole = 16
	switch d.op {
	case 0x0f:
		c := get(1)
		if c == nil {
			return errDecode
		}
		d.op, d.space = c[0], 1
		kind = twoByte[d.op]
		if d.op == 0x38 || d.op == 0x3a {
			kind = modrm
			if d.space = 2; d.op == 0x3a {
				kind, d.space = modrm|imm8, 3
			}
			if c = get(1); c == nil {
				return errDecode
			}
			d.op = c[0]
		}
	case 0xc4, 0xc5, 0x62:
		n := map[byte]int{0xc5: 1, 0xc4: 2, 0x62: 3}[d.op]
		c := get(n)
		if c == nil {
			return errDecode
		}
		d.vex, evex = true, d.op == 0x62
		last := c[0]
		d.space = 1
		if d.rex = 0x40 | ^c[0]>>7&1<<2; n > 1 {
			d.rex |= ^c[0] >> 5 & 3
			d.rex |= c[1] >> 7 << 3
			d.space = int(c[0] & 0x1f)
			last = c[1]
		}
		d.vvvv = int(^last >> 3 & 15)
		d.pre = [4]byte{0, 0x66, 0xf3, 0xf2}[last&3]
		d.whole <<= last >> 2 & 1
		if evex {
			if c[0]&8 != 0 || c[1]&4 == 0 {
				return errDecode // the registers of APX
			}
			d.space, d.whole = int(c[0]&7), 16<<(c[2]>>5&3)
			plain = d.vvvv == 0 && c[2]&0x9f == 8 && d.whole <= 64 // no mask, no single value for all
			high = int(^c[0] & 0x50)
		}
		if c = get(1); c == nil {
			return errDecode
		}
		d.op = c[0]
		if evex {
			d.odd = !plain || !d.moves()
		}
		switch d.space {
		case 1:
			if kind = twoByte[d.op] | modrm; d.op == 0x77 {
				kind = none
			}
		case 2:
			kind = modrm
		case 3:
			kind = modrm | imm8
		default:
			return errDecode
		}
	}
	if kind&invalid != 0 {
		return errDecode
	}
	var s *slot
	at, width := 0, 0
	var disp int64
	rip, sib := false, 0
	if kind&modrm != 0 {
		c := get(1)
		if c == nil {
			return errDecode
		}
		m := c[0]
		d.mod, d.reg, d.rm = int(m>>6), int(m>>3&7)|int(d.rex&4)<<1, int(m&7)|int(d.rex&1)<<3
		d.reg |= high & 16
		if d.mod == 3 {
			d.rm |= high >> 2 & 16
		}
		if d.mod != 3 {
			base, index := int(m&7), -1
			if base == 4 {
				if c = get(1); c == nil {
					return errDecode
				}
				sib = 1
				if index = int(c[0]>>3&7) | int(d.rex&2)<<2; index == 4 {
					index = -1
				}
				if base = int(c[0] & 7); base == 5 && d.mod == 0 {
					base, width = -1, 4
				}
			} else if base == 5 && d.mod == 0 {
				base, width, rip = -1, 4, true
			}
			if base >= 0 {
				base |= int(d.rex&1) << 3
				d.mem = d.mem.or(gpr(base))
				width = [3]int{0, 1, 4}[d.mod]
			}
			if index >= 0 {
				d.mem = d.mem.or(gpr(index))
			}
			at = p
			switch c = get(width); {
			case c == nil && width > 0:
				return errDecode
			case width == 1:
				disp = int64(int8(c[0]))
			case width == 4:
				disp = int64(int32(le.Uint32(c)))
			}
			d.guard = seg == 0x64 && base < 0 && index < 0 && disp == 0x28
			if (base == rbp || base == rsp) && seg == 0 {
				s = &slot{sp: base == rsp, off: disp, at: at, width: width, index: index >= 0}
				if evex && width == 1 {
					if s.off *= d.whole; d.odd {
						return errDecode // it's scaled in another way
					}
				}
			}
		}
	}
	if kind&special != 0 {
		n := 0
		switch {
		case d.op >= 0xb8:
			if n = 4; d.rex&8 != 0 {
				n = 8
			} else if d.wide16 {
				n = 2
			}
			if d.op == 0xc2 || d.op == 0xca {
				n = 2
			} else if d.op == 0xc8 {
				n = 3
			}
		default:
			n = 8 // a0 to a3: an address
		}
		c := get(n)
		if c == nil {
			return errDecode
		}
		if n == 8 {
			d.imm = int64(le.Uint64(c))
		}
	}
	if d.space == 0 && (d.op == 0xf6 || d.op == 0xf7) && d.reg&7 < 2 {
		kind |= imm8
		if d.op == 0xf7 {
			kind ^= imm8 | immz
		}
	}
	if kind&(imm8|rel8) != 0 {
		c := get(1)
		if c == nil {
			return errDecode
		}
		d.imm = int64(int8(c[0]))
	}
	if kind&(immz|rel32) != 0 {
		n := 4
		if d.wide16 && kind&immz != 0 {
			n = 2
		}
		c := get(n)
		if c == nil {
			return errDecode
		}
		if n == 4 {
			d.imm = int64(int32(le.Uint32(c)))
		} else {
			d.imm = int64(int16(le.Uint16(c)))
		}
	}
	if p > 15 {
		return errDecode
	}
	d.n = p
	d.frame = s
	if kind&(rel8|rel32) != 0 {
		d.to = d.off + p + int(d.imm)
	}

	// The key has the instruction's bytes without the parts that depend on
	// where things are.
	k := append([]byte{}, b[:p]...)
	switch {
	case kind&(rel8|rel32) != 0:
		k = []byte{d.op}
		if d.space == 1 {
			k[0] -= 0x10 // the long form of 70 to 7f
		} else if d.op == 0xe9 {
			k[0] = 0xeb
		}
	case s != nil:
		k = append(k[:at:at], b[at+width:p]...)
		k[at-1-sib] |= 0xc0 // how many bytes the offset takes
		if s.index {
			k[at-1] = k[at-1]&^7 | rbp
		} else if s.sp {
			k = append(k[:at-1], k[at:]...)
			k[at-2] = k[at-2]&^7 | rbp
		}
	case rip:
		clear(k[at : at+4])
	}
	d.key = string(k)
	d.effects(seg)
	return nil
}

// size returns how many bytes an operand of a general instruction has.
func (d *decoded) size() int64 {
	switch {
	case d.rex&8 != 0:
		return 8
	case d.wide16:
		return 2
	}
	return 4
}

// byteReg returns the register that holds an 8-bit one: ah is part of rax.
func (d *decoded) byteReg(r int) int {
	if d.rex == 0 && r >= 4 && r < 8 {
		return r - 4
	}
	return r
}

// effects fills in which registers and what memory the instruction uses.
func (d *decoded) effects(seg byte) {
	d.use = d.mem
	mem := d.mod != 3
	var acc access
	size := d.size()
	// operand notes what happens to the r/m operand.
	operand := func(a access, byteSized bool) {
		acc = a
		if byteSized {
			size = 1
		}
		if mem {
			return
		}
		r := d.rm
		if byteSized {
			r = d.byteReg(r)
		}
		if a&read != 0 {
			d.use = d.use.or(gpr(r))
			d.spGet = d.spGet || r == rsp
		}
		if a&write != 0 {
			d.def = d.def.or(gpr(r))
			if r == rsp {
				d.spSet = true
			}
		}
	}
	reg := func(a access, byteSized bool) {
		r := d.reg
		if byteSized {
			r = d.byteReg(r)
		}
		if a&read != 0 {
			d.use = d.use.or(gpr(r))
			d.spGet = d.spGet || r == rsp
		}
		if a&write != 0 {
			d.def = d.def.or(gpr(r))
			if r == rsp {
				d.spSet = true
			}
		}
	}
	op := d.op
	small := op&1 == 0
	uses := func(r ...int) {
		for _, r := range r {
			d.use = d.use.or(gpr(r))
		}
	}
	defs := func(r ...int) {
		for _, r := range r {
			d.def = d.def.or(gpr(r))
		}
	}
	setsFlags := func() { d.def = d.def.or(flagReg) }
	needsFlags := func() { d.use = d.use.or(flagReg) }
	// arith is a two-operand operation that changes its first operand.
	arith := func(which byte, first, second func(access, bool)) {
		setsFlags()
		if which == 2 || which == 3 { // adc, sbb
			needsFlags()
		}
		if second != nil {
			second(read, small)
		}
		if which == 7 {
			first(read, small)
			return
		}
		first(read|write, small)
		if second != nil && !mem && d.reg == d.rm && (which == 5 || which == 6) { // x - x, x ^ x
			d.use = regs{}
		}
	}
	switch {
	case d.vex:
		d.vector()
		return
	case d.space == 0 && op < 0x40:
		switch op & 7 {
		case 0, 1:
			arith(op>>3, operand, reg)
		case 2, 3:
			arith(op>>3, reg, operand)
		default:
			arith(op>>3, func(a access, _ bool) {
				uses(rax)
				if a&write != 0 {
					defs(rax)
				}
			}, nil)
		}
	case d.space == 0:
		switch {
		case op >= 0x50 && op < 0x58:
			r := int(op&7) | int(d.rex&1)<<3
			uses(r)
			d.push, d.sp, d.spGet = r+1, -8, r == rsp
		case op >= 0x58 && op < 0x60:
			r := int(op&7) | int(d.rex&1)<<3
			defs(r)
			d.sp = 8
			d.spSet = r == rsp
		case op == 0x63:
			reg(write, false)
			operand(read, false)
			size = 4
		case op == 0x68 || op == 0x6a:
			d.sp = -8
		case op == 0x69 || op == 0x6b:
			reg(write, false)
			operand(read, false)
			setsFlags()
		case op >= 0x70 && op < 0x80:
			d.flow = branch
			needsFlags()
		case op == 0x80 || op == 0x81 || op == 0x83:
			arith(byte(d.reg&7), operand, nil)
			if !mem && d.rm == rsp && (d.reg&7 == 0 || d.reg&7 == 5) {
				d.spSet = false
				if d.sp = d.imm; d.reg&7 == 5 {
					d.sp = -d.imm
				}
				d.key, d.spGet = "frame", false
			}
		case op == 0x84 || op == 0x85:
			reg(read, small)
			operand(read, small)
			setsFlags()
		case op == 0x86 || op == 0x87:
			reg(read|write, small)
			operand(read|write, small)
		case op == 0x88 || op == 0x89:
			reg(read, small)
			operand(write, small)
		case op == 0x8a || op == 0x8b:
			reg(write, small)
			operand(read, small)
		case op == 0x8d:
			reg(write, false)
			acc = addr
			size = 0
		case op == 0x8f:
			operand(write, false)
			d.sp, size = 8, 8
		case op == 0x90 && d.rex&1 == 0: // nop, pause
		case op >= 0x90 && op < 0x98:
			r := int(op&7) | int(d.rex&1)<<3
			uses(rax, r)
			defs(rax, r)
		case op == 0x98:
			uses(rax)
			defs(rax)
		case op == 0x99:
			uses(rax)
			defs(rdx)
		case op == 0xa8 || op == 0xa9:
			uses(rax)
			setsFlags()
		case op == 0xa4 || op == 0xa5 || op == 0xaa || op == 0xab:
			uses(rdi)
			defs(rdi)
			if op < 0xa8 {
				uses(rsi)
				defs(rsi)
			} else {
				uses(rax)
			}
			if d.rep {
				uses(rcx)
				defs(rcx)
			}
		case op >= 0xb0 && op < 0xb8:
			defs(d.byteReg(int(op&7) | int(d.rex&1)<<3))
		case op >= 0xb8 && op < 0xc0:
			defs(int(op&7) | int(d.rex&1)<<3)
		case op == 0xc0 || op == 0xc1 || op >= 0xd0 && op < 0xd4:
			operand(read|write, small)
			setsFlags()
			if op == 0xd2 || op == 0xd3 {
				uses(rcx)
			}
		case op == 0xc2 || op == 0xc3:
			d.flow = ret
		case op == 0xc6 || op == 0xc7:
			operand(write, small)
		case op == 0xc9:
			d.spSet = true
		case op == 0xcc || op == 0xf4:
			d.flow = stop
		case op >= 0xd8 && op < 0xe0:
			d.float(&acc, &size)
		case op == 0xe8:
			d.flow = call
			d.def = d.def.or(volatile86)
		case op == 0xe9 || op == 0xeb:
			d.flow = jump
		case op == 0xf6 || op == 0xf7:
			setsFlags()
			switch d.reg & 7 {
			case 0, 1:
				operand(read, small)
			case 2, 3:
				operand(read|write, small)
			case 4, 5:
				operand(read, small)
				uses(rax)
				defs(rax, rdx)
			default:
				operand(read, small)
				uses(rax, rdx)
				defs(rax, rdx)
			}
		case op == 0xfe || op == 0xff && d.reg&7 < 2:
			operand(read|write, small)
			setsFlags()
		case op == 0xff:
			if acc = read; !mem {
				uses(d.rm)
			}
			size = 8
			switch d.reg & 7 {
			case 2:
				d.flow = call
				d.def = d.def.or(volatile86)
			case 4:
				d.flow = computed
			case 6:
				d.sp = -8
			default:
				d.odd = true
			}
		default:
			d.odd = true
		}
	case d.space == 1:
		switch {
		case op == 0x0b:
			d.flow = stop
		case op == 0x05:
			uses(rax, rdi, rsi, rdx, 10, 8, 9)
			defs(rax, rcx, 11)
		case op >= 0x18 && op < 0x20: // hints, such as endbr64
			d.use = regs{}
			acc = addr
		case op == 0x31:
			defs(rax, rdx)
		case op >= 0x40 && op < 0x50:
			needsFlags()
			reg(read|write, false)
			operand(read, false)
		case op >= 0x80 && op < 0x90:
			d.flow = branch
			needsFlags()
		case op >= 0x90 && op < 0xa0:
			needsFlags()
			operand(write, true)
		case op == 0xa2:
			uses(rax, rcx)
			defs(rax, rbx, rcx, rdx)
		case op == 0xa3:
			reg(read, false)
			operand(read, false)
			setsFlags()
		case op == 0xab || op == 0xb3 || op == 0xbb:
			reg(read, false)
			operand(read|write, false)
			setsFlags()
		case op == 0xba:
			operand(read|write, false)
			setsFlags()
		case op == 0xa4 || op == 0xa5 || op == 0xac || op == 0xad:
			if op&1 == 1 {
				uses(rcx)
			}
			reg(read, false)
			operand(read|write, false)
			setsFlags()
		case op == 0xaf:
			reg(read|write, false)
			operand(read, false)
			setsFlags()
		case op == 0xb0 || op == 0xb1:
			uses(rax)
			defs(rax)
			reg(read, small)
			operand(read|write, small)
			setsFlags()
		case op == 0xb6 || op == 0xbe:
			reg(write, false)
			operand(read, true)
		case op == 0xb7 || op == 0xbf:
			reg(write, false)
			operand(read, false)
			size = 2
		case op == 0xb8 || op == 0xbc || op == 0xbd:
			reg(write, false)
			operand(read, false)
			setsFlags()
		case op == 0xc0 || op == 0xc1:
			reg(read|write, small)
			operand(read|write, small)
			setsFlags()
		case op >= 0xc8 && op < 0xd0:
			r := int(op&7) | int(d.rex&1)<<3
			uses(r)
			defs(r)
		case op == 0xae: // fences, and the floating-point state
			acc = read | write
			size = 0
			d.odd = mem
		default:
			d.vector()
			return
		}
	default:
		d.vector()
		return
	}
	if d.space == 0 && !mem && d.rex&8 != 0 && (op == 0x89 && d.reg == rsp || op == 0x8b && d.rm == rsp) {
		// mov reg, rsp is lea reg, [rsp+0].
		r := d.reg + d.rm - rsp
		d.key, d.spGet = string([]byte{0x48 | byte(r>>3<<2), 0x8d, 0xc5 | byte(r&7<<3)}), false
		d.frame, acc, size = &slot{sp: true}, addr, 0
	}
	if s := d.frame; d.space == 0 && op == 0x8d && d.rex&8 != 0 && d.reg == rsp && s != nil && s.sp && !s.index {
		d.sp, d.spSet, d.frame = s.off, false, nil // like sub
	}
	d.finish(acc, size)
}

func (d *decoded) finish(a access, size int64) {
	if d.frame != nil {
		if d.frame.access, d.frame.size = a, size; a == 0 {
			d.frame.access, d.frame.size, d.odd = read|write, 0, true
		}
	}
}

// float is an x87 instruction. long double needs them.
func (d *decoded) float(acc *access, size *int64) {
	if d.mod == 3 {
		if d.op == 0xd9 && d.rm >= 0 && (d.reg == 5 && d.rm < 7) {
			d.def = d.def.or(x87) // a constant
			return
		}
		d.use = d.use.or(x87)
		if d.op == 0xdf && d.reg == 4 {
			d.def = d.def.or(gpr(rax))
		}
		if d.op == 0xdb || d.op == 0xdf {
			d.def = d.def.or(flagReg)
		}
		return
	}
	*size = [8]int64{4, 4, 4, 4, 8, 8, 2, 2}[d.op-0xd8]
	*acc = read
	load := d.op&1 == 1 && d.reg&7 == 0
	switch {
	case d.op&1 == 1 && d.reg&7 >= 1 && d.reg&7 <= 3 && !(d.op == 0xd9 && d.reg&7 == 1):
		*acc = write
	case d.op == 0xdb && d.reg&7 == 5:
		load, *size = true, 10
	case d.op == 0xdb && d.reg&7 == 7:
		*acc, *size = write, 10
	case d.op == 0xdf && d.reg&7 == 5:
		load, *size = true, 8
	case d.op == 0xdf && d.reg&7 == 7:
		*acc, *size = write, 8
	case d.op == 0xd9 && d.reg&7 == 5:
		return // the control word
	case d.op == 0xd9 && d.reg&7 == 7:
		*acc, *size = write, 2
		return
	case d.op&1 == 1 && d.reg&7 != 0:
		*acc, *size = read|write, 0
		d.odd = true
	}
	if load {
		d.def = d.def.or(x87)
	} else {
		d.use = d.use.or(x87)
	}
}

// moves reports whether an instruction only moves a whole vector.
func (d *decoded) moves() bool {
	switch d.op {
	case 0x10, 0x11, 0x28, 0x29, 0x2b, 0xe7:
		return d.space == 1 && d.pre&0xf0 != 0xf0
	case 0x6f, 0x7f:
		return d.space == 1 && d.pre != 0
	}
	return false
}

// vector is an SSE or AVX instruction, or one of the newer ones for general
// registers.
func (d *decoded) vector() {
	mem := d.mod != 3
	op := d.op
	whole, word := d.whole, int64(4)
	if d.rex&8 != 0 {
		word = 8
	}
	size := whole
	switch d.pre {
	case 0xf2:
		size = 8
	case 0xf3:
		size = 4
	}
	acc := read
	uses := func(r regs) { d.use = d.use.or(r) }
	src := func() {
		if !mem {
			uses(xmm(d.rm))
		}
	}
	sets := func() { d.def = d.def.or(xmm(d.reg)) }
	general := func(a access) {
		if acc = a; mem {
		} else if a == write {
			d.def = d.def.or(gpr(d.rm))
		} else {
			uses(gpr(d.rm))
		}
	}
	// AVX has the first operand apart from the result.
	first, left := d.reg, d.vvvv != 0
	if d.vex {
		first = d.vvvv
	}
	old := func() {
		uses(xmm(first))
		left = false
	}
	fills := func() { left = false } // only gives the part of the result that nobody asked for

	switch {
	case d.space == 2 && op >= 0xf0:
		d.bits(general)
		size, left = d.size(), false
	case d.space == 2:
		d.odd = d.odd || d.pre != 0x66
		small := map[byte]int64{0x13: whole / 2, 0x18: 4, 0x19: 8, 0x1a: 16, 0x1c: whole, 0x1d: whole, 0x1e: whole,
			0x20: whole / 2, 0x21: whole / 4, 0x22: whole / 8, 0x23: whole / 2, 0x24: whole / 4, 0x25: whole / 2, 0x2a: whole,
			0x30: whole / 2, 0x31: whole / 4, 0x32: whole / 8, 0x33: whole / 2, 0x34: whole / 4, 0x35: whole / 2,
			0x41: 16, 0x58: 4, 0x59: 8, 0x5a: 16, 0x78: 1, 0x79: 2, 0xdb: 16}
		src()
		switch n := small[op]; {
		case n > 0:
			size = n
			sets()
		case op == 0x17 || d.vex && (op == 0x0e || op == 0x0f):
			uses(xmm(d.reg))
			d.def = flagReg
		case !d.vex && (op == 0x10 || op == 0x14 || op == 0x15):
			uses(xmm(0))
			old()
			sets()
		case d.vex && (op&0xf >= 6 && op >= 0x96 && op < 0xc0): // a*b+c
			uses(xmm(d.reg))
			old()
			sets()
			if op&0xf >= 9 && op&1 == 1 {
				size = word
			}
		case op < 0x0d || op == 0x16 || op == 0x28 || op == 0x29 || op == 0x2b || op >= 0x36 && op < 0x41 || op >= 0x45 && op < 0x48 || op >= 0xdc && op < 0xe0:
			old()
			sets()
		default:
			d.odd = true
		}
	case d.space == 3 && op == 0xf0: // rorx
		general(read)
		d.def, size = gpr(d.reg), word
		d.odd = d.odd || !d.vex
	case d.space == 3:
		d.odd = d.odd || d.pre != 0x66
		switch op {
		case 0x00, 0x01, 0x04, 0x05, 0x08, 0x09, 0xdf:
			src()
			sets()
		case 0x0a, 0x0b:
			src()
			sets()
			fills()
			size = 4 << (op & 1)
		case 0x14, 0x15, 0x16, 0x17:
			general(write)
			uses(xmm(d.reg))
			size = [4]int64{1, 2, word, 4}[op&3]
		case 0x19, 0x39:
			acc, size = write, 16
			if uses(xmm(d.reg)); !mem {
				d.def = xmm(d.rm)
			}
		case 0x20, 0x22:
			general(read)
			old()
			sets()
			if size = 1; op == 0x22 {
				size = word
			}
		case 0x4a, 0x4b, 0x4c:
			uses(xmm(int(d.imm >> 4 & 15)))
			d.odd = d.odd || !d.vex
			fallthrough
		case 0x02, 0x06, 0x0c, 0x0d, 0x0e, 0x0f, 0x18, 0x21, 0x38, 0x40, 0x41, 0x42, 0x44, 0x46:
			src()
			old()
			sets()
			if op == 0x18 || op == 0x38 {
				size = 16
			} else if op == 0x21 {
				size = 4
			}
		default:
			d.odd = true
		}
	default:
		switch op {
		case 0x77: // vzeroupper, vzeroall
			if d.odd = !d.vex; whole > 16 {
				d.def = regs{v: 0xffffffff}
			}
		case 0x10, 0x28, 0x6f: // loads
			src()
			sets()
			if op == 0x10 && !mem && size < 16 {
				old() // the rest of it stays
			}
			if op == 0x6f {
				size = whole
				d.odd = d.odd || d.pre == 0 // MMX
			}
		case 0x12, 0x16:
			src()
			sets()
			switch {
			case d.pre == 0xf3 || d.pre == 0xf2 && whole > 16:
				size = whole
			case d.pre == 0xf2:
			default:
				old()
				size = 8
			}
		case 0x11, 0x29, 0x7f, 0x13, 0x17, 0xe7, 0x2b, 0xd6: // stores
			acc = write
			uses(xmm(d.reg))
			if !mem {
				d.def = xmm(d.rm)
				if d.vex && op == 0x11 && size < 16 {
					old()
				}
			}
			switch op {
			case 0x13, 0x17, 0xd6:
				size = 8
			case 0x7f:
				size = whole
				d.odd = d.odd || d.pre == 0
			}
		case 0x6e: // from a general register or memory
			general(read)
			sets()
			size = word
		case 0x7e:
			if d.pre == 0xf3 {
				src()
				sets()
				size = 8
				break
			}
			general(write)
			uses(xmm(d.reg))
			size = word
		case 0x2a: // from an integer
			general(read)
			sets()
			fills()
			size = word
			d.odd = d.odd || d.pre&0xf0 != 0xf0
		case 0x2c, 0x2d, 0x50, 0xd7, 0xc5: // to an integer
			src()
			d.def = gpr(d.reg)
		case 0x2e, 0x2f:
			src()
			uses(xmm(d.reg))
			d.def = flagReg
			if size = 4; d.pre == 0x66 {
				size = 8
			}
		case 0x51, 0x52, 0x53, 0x5a, 0x5b, 0xe6, 0x70: // the old value doesn't count
			src()
			sets()
			switch {
			case op == 0xe6 && d.pre == 0xf3:
				size = whole / 2
			case op > 0x5a:
				size = whole
			case size < 16:
				fills()
			}
		case 0xc4:
			general(read)
			old()
			sets()
			size = 2
		case 0x71, 0x72, 0x73: // shifts by a constant
			uses(xmm(d.rm))
			if d.def = xmm(d.rm); d.vex {
				d.def, left = xmm(d.vvvv), false
			}
		default:
			src()
			old()
			sets()
			if (op == 0x57 || op == 0xef) && !mem && first == d.rm { // x ^ x
				d.use = regs{}
			}
			if op >= 0x60 && op != 0xc2 && op != 0xc6 {
				size = whole
				d.odd = d.odd || d.pre == 0
			}
			switch {
			case op == 0x14, op == 0x15, op >= 0x54 && op < 0x60, op >= 0x60 && op < 0x77, op == 0x7c, op == 0x7d, op == 0xc2, op == 0xc6,
				op >= 0xd0 && op != 0xf0 && op != 0xf7:
			default:
				d.odd = true
			}
		}
	}
	if d.odd = d.odd || left; d.odd { // left: it has an operand that isn't known here
		size = 0
	}
	d.finish(acc, size)
}

// bits is an instruction for general registers.
func (d *decoded) bits(general func(access)) {
	reg, other := gpr(d.reg), gpr(d.vvvv)
	switch {
	case !d.vex && d.op < 0xf2 && !d.rep: // movbe
		if d.op == 0xf1 {
			general(write)
			d.use = d.use.or(reg)
		} else {
			general(read)
			d.def = d.def.or(reg)
		}
		return
	case !d.vex:
		d.odd = true
	case d.op == 0xf3 && d.reg&7 >= 1 && d.reg&7 <= 3: // blsr, blsmsk, blsi
		d.def = other.or(flagReg)
	case d.op == 0xf6 && d.pre == 0xf2: // mulx
		d.use, d.def = d.use.or(gpr(rdx)), reg.or(other)
	case d.op == 0xf2 || d.op == 0xf5 && d.pre == 0 || d.op == 0xf7 && d.pre == 0: // andn, bzhi, bextr
		d.use, d.def = d.use.or(other), reg.or(flagReg)
	case d.op == 0xf5 || d.op == 0xf7: // pdep, pext, shlx, sarx, shrx
		d.use, d.def = d.use.or(other), reg
	default:
		d.odd = true
	}
	general(read)
}
