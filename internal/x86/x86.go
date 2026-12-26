// Package x86 finds the instructions in x86-64 code: how long each one is and
// where it jumps to.
package x86

type Kind uint8

const (
	Other Kind = iota
	Nop
	Jump    // to a fixed place
	JumpIf  // the same, on a condition
	Call    // of a fixed place
	CallAny // through a register or memory
	JumpAny // the same without a return
	Return
)

// Inst is one instruction.
type Inst struct {
	Len  int
	Kind Kind
	Rel  int64 // of a Jump, JumpIf or Call: the target, from the end of the instruction
	Cond byte  // of a JumpIf: which condition
	Disp int   // where the 4 bytes of a place relative to its end are in it, or 0
	Off  int64 // what it adds to a register for an address, if that isn't in the stack
	Imm  int   // how many bytes of a constant it ends with
	Sum  bool  // it adds the constant to a register, takes it away or shifts by it
}

const (
	modrm = 1 << iota
	imm8
	immz // 4 bytes, or 2 with an operand size prefix
	bad
)

var one, two, apx [256]uint8 // apx: the old instructions with an EVEX prefix, map 4

func init() {
	set := func(t *[256]uint8, v uint8, spans ...int) {
		for i := 0; i < len(spans); i += 2 {
			for b := spans[i]; b <= spans[i+1]; b++ {
				t[b] = v
			}
		}
	}
	for b := 0; b < 0x40; b += 8 {
		set(&one, modrm, b, b+3)
		one[b+4], one[b+5], one[b+6], one[b+7] = imm8, immz, bad, bad
	}
	set(&one, bad, 0x60, 0x62, 0x64, 0x67, 0x82, 0x82, 0x9a, 0x9a, 0xce, 0xce, 0xd4, 0xd6, 0xea, 0xea, 0xf0, 0xf0, 0xf2, 0xf3)
	set(&one, modrm, 0x63, 0x63, 0x84, 0x8f, 0xd0, 0xd3, 0xd8, 0xdf, 0xf6, 0xf7, 0xfe, 0xff)
	set(&one, modrm|imm8, 0x6b, 0x6b, 0x80, 0x80, 0x83, 0x83, 0xc0, 0xc1, 0xc6, 0xc6)
	set(&one, modrm|immz, 0x69, 0x69, 0x81, 0x81, 0xc7, 0xc7)
	set(&one, imm8, 0x6a, 0x6a, 0x70, 0x7f, 0xa8, 0xa8, 0xb0, 0xb7, 0xcd, 0xcd, 0xe0, 0xe7, 0xeb, 0xeb)
	set(&one, immz, 0x68, 0x68, 0xa9, 0xa9, 0xb8, 0xbf)

	set(&two, modrm, 0x00, 0x03, 0x0d, 0x0d, 0x10, 0x23, 0x28, 0x2f, 0x38, 0x38, 0x40, 0x6f, 0x74, 0x76, 0x78, 0x7f,
		0x90, 0x9f, 0xa3, 0xa3, 0xa5, 0xa5, 0xab, 0xab, 0xad, 0xc1, 0xc3, 0xc3, 0xc7, 0xc7, 0xd0, 0xff)
	set(&two, modrm|imm8, 0x0f, 0x0f, 0x3a, 0x3a, 0x70, 0x73, 0xa4, 0xa4, 0xac, 0xac, 0xba, 0xba, 0xc2, 0xc2, 0xc4, 0xc6)
	set(&two, bad, 0x04, 0x04, 0x0a, 0x0a, 0x0c, 0x0c, 0x24, 0x27, 0x36, 0x36, 0x39, 0x39, 0x3b, 0x3f, 0xa6, 0xa7)

	set(&apx, bad, 0x00, 0xff)
	for b := 0; b < 0x40; b += 8 {
		set(&apx, modrm, b, b+3)
	}
	set(&apx, modrm, 0x40, 0x4f, 0x60, 0x61, 0x65, 0x66, 0x84, 0x85, 0x88, 0x88, 0x8f, 0x8f, 0xa5, 0xa5, 0xad, 0xad, 0xaf, 0xaf,
		0xd0, 0xd3, 0xf0, 0xf2, 0xf4, 0xf9, 0xfc, 0xfc, 0xfe, 0xff)
	set(&apx, modrm|imm8, 0x24, 0x24, 0x2c, 0x2c, 0x6b, 0x6b, 0x80, 0x80, 0x83, 0x83, 0xc0, 0xc1)
	set(&apx, modrm|immz, 0x69, 0x69, 0x81, 0x81)
}

// Decode reads the instruction at the start of b. It returns false if it
// doesn't know it.
func Decode(b []byte) (in Inst, ok bool) {
	i, short, wide, rep, high, segment := 0, false, false, false, false, false
	at := func(n int) byte {
		if n < len(b) {
			return b[n]
		}
		return 0
	}
prefixes:
	for ; i < 15; i++ {
		switch at(i) {
		case 0x66:
			short = true
		case 0xf3:
			rep = true
		case 0x64, 0x65:
			segment = true
		case 0x67, 0xf2, 0x2e, 0x36, 0x3e, 0x26, 0xf0:
		default:
			break prefixes
		}
	}
	second := false
	switch {
	case at(i)&0xf0 == 0x40:
		wide, high = at(i)&8 != 0, at(i)&1 != 0
		i++
	case at(i) == 0xd5: // REX2, not for every instruction
		wide, high, second = at(i+1)&8 != 0, at(i+1)&0x11 != 0, at(i+1)&0x80 != 0
		i += 2
		switch op := at(i); {
		case second && (op>>4 == 3 || op>>4 == 8),
			!second && (op>>4 == 4 || op>>4 == 7 || op>>4 == 10 || op>>4 == 14 || op == 0x0f || op == 0x62 || op == 0xc4 || op == 0xc5):
			return in, false
		}
	}
	op := at(i)
	i++
	form, space := one[op], 0
	switch {
	case second:
		form, space = two[op], 1
	case op == 0x0f:
		op, space = at(i), 1
		form = two[op]
		i++
		if op == 0x38 || op == 0x3a {
			i++
		}
	case op == 0xc4, op == 0xc5, op == 0x62:
		evex := op == 0x62
		space = 1
		switch {
		case op == 0xc5:
			i++
		case op == 0xc4:
			space = int(at(i) & 0x1f)
			i += 2
		default:
			space = int(at(i) & 7)
			i += 3
		}
		if evex {
			short, wide = at(i-2)&3 == 1, at(i-2)&0x80 != 0
		}
		op = at(i)
		i++
		switch form = modrm; {
		case evex && space == 4:
			form = apx[op]
		case space == 1 && op == 0x77:
			form = 0
		case space == 3 || space == 1 && two[op]&imm8 != 0:
			form |= imm8
		case space == 0 || space == 4 || space > 6:
			return in, false
		}
		if space != 4 {
			space = 2
		}
	}
	if form&bad != 0 {
		return in, false
	}
	reg, direct := byte(0), false
	if form&modrm != 0 {
		m := at(i)
		i++
		mod, rm := m>>6, m&7
		reg, direct = m>>3&7, mod == 3
		base := rm
		if mod != 3 && rm == 4 {
			if base = at(i) & 7; mod == 0 && base == 5 {
				in.Off = rel(b, i+1, 4)
				i += 4
			}
			i++
		}
		stack := !high && (base == 4 || base == 5)
		switch {
		case mod == 1:
			if !stack {
				in.Off = rel(b, i, 1)
			}
			i++
		case mod == 2:
			if !stack {
				in.Off = rel(b, i, 4)
			}
			i += 4
		case mod == 0 && rm == 5:
			in.Disp = i
			i += 4
		}
	}
	args := i
	if form&imm8 != 0 {
		i++
	}
	if form&immz != 0 {
		switch {
		case space == 0 && op&0xf8 == 0xb8 && wide:
			i += 8
		case short && !wide:
			i += 2
		default:
			i += 4
		}
	}
	switch {
	case space == 0 || space == 4:
		switch {
		case op >= 0xa0 && op <= 0xa3:
			i += 8
		case op == 0xc2 || op == 0xca:
			i += 2
		case op == 0xc8:
			i += 3
		case op == 0xe8 || op == 0xe9:
			i += 4
		case op == 0xf6 && reg < 2:
			i++
		case op == 0xf7 && reg < 2 && short && !wide:
			i += 2
		case op == 0xf7 && reg < 2:
			i += 4
		}
	case space == 1 && op&0xf0 == 0x80:
		i += 4
	}
	if i > len(b) || i > 15 {
		return in, false
	}
	in.Len = i
	rel8 := func() int64 { return rel(b, i-1, 1) }
	rel32 := func() int64 { return rel(b, i-4, 4) }
	switch {
	case space == 0 && op == 0x90 && !rep && !high, space == 1 && op == 0x1f:
		in.Kind = Nop
	case space == 0 && op == 0xeb:
		in.Kind, in.Rel = Jump, rel8()
	case space == 0 && op == 0xe9:
		in.Kind, in.Rel = Jump, rel32()
	case space == 0 && op == 0xe8:
		in.Kind, in.Rel = Call, rel32()
	case space == 0 && op&0xf0 == 0x70:
		in.Kind, in.Rel, in.Cond = JumpIf, rel8(), op&0xf
	case space == 1 && op&0xf0 == 0x80:
		in.Kind, in.Rel, in.Cond = JumpIf, rel32(), op&0xf
	case space == 0 && op >= 0xe0 && op <= 0xe3:
		in.Kind, in.Rel, in.Cond = JumpIf, rel8(), op
	case space == 0 && op == 0xff && (reg == 2 || reg == 3):
		in.Kind = CallAny
	case space == 0 && op == 0xff && (reg == 4 || reg == 5):
		in.Kind = JumpAny
	case space == 0 && (op == 0xc2 || op == 0xc3):
		in.Kind = Return
	}
	if segment {
		in.Off = 0
	}
	if in.Kind == Other {
		in.Imm = i - args
		in.Sum = in.Imm > 0 && space == 0 && (direct && (op >= 0x80 && op <= 0x83 && (reg == 0 || reg == 5) || op&0xfe == 0xc0) || op == 0x05 || op == 0x2d)
	}
	return in, true
}

// rel reads a signed number of n bytes, or 0 if b ends before.
func rel(b []byte, at, n int) (v int64) {
	if at+n > len(b) {
		return 0
	}
	for i := n - 1; i >= 0; i-- {
		v = v<<8 | int64(b[at+i])
	}
	return v << (64 - 8*n) >> (64 - 8*n)
}

// Constant returns the constant at the end of an instruction.
func (in Inst) Constant(b []byte) int64 { return rel(b, in.Len-in.Imm, in.Imm) }
