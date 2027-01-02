package code

import "slices"

func signed(b []byte) int64 {
	switch len(b) {
	case 1:
		return int64(int8(b[0]))
	case 2:
		return int64(int16(le.Uint16(b)))
	case 4:
		return int64(int32(le.Uint32(b)))
	}
	return 0
}

// x86 decodes an x86-64 instruction. What it doesn't know about, it takes for
// something that reads and changes its operands.
func x86(b []byte) (in insn, err error) {
	in = insn{base: noReg, from: noReg, to: noReg}
	i := 0
	at := func(n int) []byte { // the next n bytes
		if i+n > len(b) {
			err = errUnusual
			return make([]byte, n)
		}
		i += n
		return b[i-n : i]
	}
	var rex, pre byte
	wide16, far, vex := false, false, false
	third, unit := 0, 1
	op := 0
prefixes:
	for {
		c := at(1)[0]
		switch {
		case c == 0x66:
			wide16 = true
		case c == 0xf2 || c == 0xf3:
			pre = c
		case c == 0x64 || c == 0x65:
			far = true
		case c == 0x2e || c == 0x36 || c == 0x3e || c == 0x26 || c == 0xf0:
		case c == 0x67:
			return in, errUnusual
		case c&0xf0 == 0x40:
			rex = c
			op = int(at(1)[0])
			break prefixes
		default:
			op = int(c)
			break prefixes
		}
		if err != nil {
			return in, err
		}
	}
	vector := 16
	switch {
	case op == 0x0f:
		op = 0x0f00 | int(at(1)[0])
		if op == 0x0f38 || op == 0x0f3a {
			op = op<<8 | int(at(1)[0])
		}
	case op == 0xc5 || op == 0xc4:
		vex = true
		m, p := 1, at(1)[0]
		rex = ^p >> 5 & 4
		if op == 0xc4 {
			m = int(p & 31)
			rex = ^p >> 5 & 7
			p = at(1)[0]
			rex |= p >> 7 << 3
		}
		third = int(^p >> 3 & 15)
		vector <<= p >> 2 & 1
		wide16, pre = p&3 == 1, [4]byte{0, 0, 0xf3, 0xf2}[p&3]
		op = map[int]int{1: 0x0f00, 2: 0x0f3800, 3: 0x0f3a00}[m] | int(at(1)[0])
		if m < 1 || m > 3 {
			return in, errUnusual
		}
	case op == 0x62:
		vex = true
		p := at(3)
		m := int(p[0] & 7)
		rex = ^p[0]>>5&7 | p[1]>>7<<3
		third = int(^p[1] >> 3 & 15)
		// No masks, rounding, or registers above 15.
		if p[0]&0x18 != 0x10 || p[1]&4 == 0 || p[2]&0x9f != 8 || p[2]>>5 == 3 || m < 1 || m > 3 {
			return in, errUnusual
		}
		vector <<= p[2] >> 5
		wide16, pre = p[1]&3 == 1, [4]byte{0, 0, 0xf3, 0xf2}[p[1]&3]
		op = map[int]int{1: 0x0f00, 2: 0x0f3800, 3: 0x0f3a00}[m] | int(at(1)[0])
		w := 4
		if rex&8 != 0 {
			w = 8
		}
		if unit = spread(op, pre, wide16, w, vector); unit == 0 {
			return in, errUnusual
		}
	}

	size := 4
	if rex&8 != 0 {
		size = 8
	} else if wide16 {
		size = 2
	}
	immz := min(size, 4)

	one, two := op < 0x100, op >= 0x0f00 && op < 0x1000
	low := op & 0xff
	modrm, imm := false, 0
	switch {
	case one && low < 0x40:
		switch op & 7 {
		case 0, 1, 2, 3:
			modrm = true
		case 4:
			imm = 1
		case 5:
			imm = immz
		default:
			return in, errUnusual
		}
	case one:
		switch {
		case low < 0x60, low >= 0x90 && low <= 0x9f && low != 0x9a, low >= 0xa4 && low <= 0xa7, low >= 0xaa && low <= 0xaf,
			low == 0xc3, low == 0xcb, low == 0xcc, low == 0xc9, low == 0xd7, low >= 0xec && low <= 0xef, low == 0xf4, low == 0xf5, low >= 0xf8 && low <= 0xfd:
		case low == 0x63, low >= 0x84 && low <= 0x8f, low >= 0xd0 && low <= 0xd3, low >= 0xd8 && low <= 0xdf, low == 0xfe, low == 0xff:
			modrm = true
		case low == 0x68, low == 0xa9:
			imm = immz
		case low == 0x69, low == 0x81, low == 0xc7:
			modrm, imm = true, immz
		case low == 0x6a, low >= 0x70 && low < 0x80, low == 0xa8, low >= 0xb0 && low < 0xb8, low == 0xcd, low >= 0xe0 && low <= 0xe7, low == 0xeb:
			imm = 1
		case low == 0x6b, low == 0x80, low == 0x83, low == 0xc0, low == 0xc1, low == 0xc6:
			modrm, imm = true, 1
		case low >= 0xb8 && low < 0xc0:
			imm = size
		case low == 0xc2, low == 0xca:
			imm = 2
		case low == 0xc8:
			imm = 3
		case low == 0xe8, low == 0xe9:
			imm = 4
		case low == 0xf6, low == 0xf7:
			modrm = true // and an immediate for two of them, below
		default:
			return in, errUnusual
		}
	case two:
		switch {
		case low >= 0x80 && low < 0x90:
			imm = 4
		case low == 0x05, low == 0x06, low == 0x08, low == 0x09, low == 0x0b, low >= 0x30 && low <= 0x35, low == 0x77, low >= 0xa0 && low <= 0xa2, low >= 0xa8 && low <= 0xaa, low >= 0xc8 && low < 0xd0:
		case low >= 0x70 && low <= 0x73, low == 0xa4, low == 0xac, low == 0xba, low == 0xc2, low >= 0xc4 && low <= 0xc6:
			modrm, imm = true, 1
		default:
			modrm = true
		}
	case op>>8 == 0x0f38:
		modrm = true
	default:
		modrm, imm = true, 1
	}

	var reg, rm, digit int
	direct := false
	index := noReg
	if modrm {
		c := at(1)[0]
		mod := c >> 6
		digit = int(c >> 3 & 7)
		reg, rm = digit|int(rex&4)<<1, int(c&7)|int(rex&1)<<3
		direct = mod == 3
		if direct && unit > 1 && rex&2 != 0 { // a register above 15
			return in, errUnusual
		}
		if !direct {
			in.base = rm
			if c&7 == 4 {
				s := at(1)[0]
				in.base = int(s&7) | int(rex&1)<<3
				if x := int(s>>3&7) | int(rex&2)<<2; x != 4 {
					index = x
				}
				if s&7 == 5 && mod == 0 {
					in.base = noReg
					in.off = signed(at(4))
				}
			} else if c&7 == 5 && mod == 0 {
				in.base = noReg // relative to the instruction
				at(4)
			}
			switch mod {
			case 1:
				in.off = signed(at(1)) * int64(unit)
			case 2:
				in.off = signed(at(4))
			}
			switch in.base {
			case 4:
				in.base = sp
			case 5:
				in.base = fp
			}
			if far {
				in.base = noReg
			}
		}
		if (op == 0xf6 || op == 0xf7) && digit < 2 {
			imm = 1
			if op == 0xf7 {
				imm = immz
			}
		}
	}
	value := signed(at(imm))
	in.size = i
	if err != nil {
		return in, err
	}
	if index != noReg {
		in.some, in.at = true, index+1
		in.reads = append(in.reads, index)
	}

	in.n = size
	if one && op&1 == 0 && (low < 0x40 || low >= 0x80 && low < 0x90 || low == 0xc6 || low == 0xf6 || low == 0xfe) {
		in.n = 1
		if rex == 0 && modrm { // ah and such
			if reg&^3 == 4 && low < 0x90 && low != 0x80 {
				reg &= 3
				in.reads = append(in.reads, reg)
				in.writes = append(in.writes, reg)
			}
			if direct && rm&^3 == 4 {
				rm &= 3
				in.reads = append(in.reads, rm)
				in.writes = append(in.writes, rm)
			}
		}
	}

	// Moves.
	move := func(a, b int, toMem bool) insn { // a and the operand b, in the direction toMem
		switch {
		case !direct:
			in.regs = []int{a}
			in.mem = load
			if toMem {
				in.mem = store
			}
		case toMem:
			in.from, in.to = a, b
		default:
			in.from, in.to = b, a
		}
		return in
	}
	vecSize := func() int {
		switch {
		case pre == 0xf3:
			return 4
		case pre == 0xf2:
			return 8
		}
		return vector
	}
	if vex && pre != 0 && direct && (op == 0x0f10 || op == 0x0f11) && third != reg && third != rm { // the upper part
		in.reads = append(in.reads, Vec+third)
	}
	switch {
	case op == 0x88 || op == 0x89:
		if direct && rm == 5 && reg == 4 && size == 8 {
			in.frame = true
			return in, nil
		}
		if direct && rm == 4 {
			in.lost = true
			return in, nil
		}
		return move(reg, rm, true), nil
	case op == 0x8a || op == 0x8b:
		if direct && reg == 5 && rm == 4 && size == 8 {
			in.frame = true
			return in, nil
		}
		if reg == 4 {
			in.lost = true
			return in, nil
		}
		return move(reg, rm, false), nil
	case op == 0x8d:
		in.mem, in.writes = address, append(in.writes, reg)
		if reg == 4 {
			in.lost = true
		}
		return in, nil
	case op == 0x0f10 || op == 0x0f11 || op == 0x0f28 || op == 0x0f29:
		if op&0xf0 == 0x20 {
			in.n = vector
		} else {
			in.n = vecSize()
		}
		return move(Vec+reg, Vec+rm, op&1 == 1), nil
	case (op == 0x0f6f || op == 0x0f7f) && (wide16 || pre != 0):
		in.n = vector
		return move(Vec+reg, Vec+rm, op == 0x0f7f), nil
	case op == 0x0fd6 && wide16:
		in.n = 8
		return move(Vec+reg, Vec+rm, true), nil
	case op == 0x0f13 && !direct:
		in.n = 8
		return move(Vec+reg, 0, true), nil
	case op == 0x0f7e && pre == 0xf3:
		in.n = 8
		return move(Vec+reg, Vec+rm, false), nil
	case (op == 0x0f7e || op == 0x0f6e) && wide16:
		in.n = max(size, 4)
		return move(Vec+reg, rm, op == 0x0f7e), nil
	}

	if vex {
		in.n = vector
		return avx(in, op, pre, direct, reg, rm, third, digit, value)
	}

	switch {
	case one && low >= 0x50 && low < 0x58:
		in.push, in.mem, in.base, in.n, in.sp = true, store, sp, 8, -8
		in.regs = []int{low&7 | int(rex&1)<<3}
		return in, nil
	case one && low >= 0x58 && low < 0x60:
		in.sp, in.writes = 8, append(in.writes, low&7|int(rex&1)<<3)
		return in, nil
	case op == 0x68 || op == 0x6a:
		in.push, in.mem, in.base, in.n, in.sp = true, store, sp, 8, -8
		return in, nil
	case (op == 0x81 || op == 0x83) && direct && rm == 4:
		switch digit {
		case 0:
			in.sp = value
		case 5:
			in.sp = -value
		case 7:
		default:
			in.lost = true
		}
		return in, nil
	case op == 0xe8:
		in.flow = call
		return in, nil
	case op == 0xff && digit == 2:
		in.flow = call
		if direct {
			in.reads = append(in.reads, rm)
		} else {
			in.mem = load
		}
		return in, nil
	case op == 0xe9, op == 0xeb, one && low >= 0x70 && low < 0x80, two && low >= 0x80 && low < 0x90, one && low >= 0xe0 && low < 0xe4:
		in.flow, in.jump, in.cond = jump, value+int64(in.size), op != 0xe9 && op != 0xeb
		return in, nil
	case op == 0xc3, op == 0xc2, op == 0xc9, op == 0xf4, op == 0xcc, op == 0x0f0b, op == 0xff && digit > 2 && digit < 6:
		in.flow, in.ret = jump, op == 0xc3
		return in, nil
	case op == 0xc8, op == 0xcb, op == 0xca, op == 0x9d, op == 0x9c:
		return in, errUnusual
	case one && (low == 0xa4 || low == 0xa5 || low == 0xaa || low == 0xab):
		in.mem, in.base = store, 7
		in.writes = append(in.writes, 1, 6, 7)
		return in, nil
	case op == 0x99:
		in.reads, in.writes = append(in.reads, 0), append(in.writes, 2)
		return in, nil
	case op == 0x98:
		in.reads, in.writes = append(in.reads, 0), append(in.writes, 0)
		return in, nil
	case op == 0x90:
		return in, nil
	case one && low >= 0xb0 && low < 0xc0:
		in.writes = append(in.writes, low&7|int(rex&1)<<3)
		return in, nil
	case !modrm:
		in.reads, in.writes = append(in.reads, 0), append(in.writes, 0, 1, 2, 3)
		return in, nil
	case two && low >= 0x18 && low <= 0x1f, op == 0x0f0d:
		return insn{size: in.size, base: noReg, from: noReg, to: noReg}, nil // a hint
	}

	// The rest: a register and an operand, or an operand alone.
	bank, other := 0, 0
	if op >= 0x0f00 && vectors(op) {
		bank, other = Vec, Vec
		switch op {
		case 0x0f2a:
			if wide16 || pre != 0 {
				other = 0
			}
		case 0x0f2c, 0x0f2d, 0x0f50, 0x0fd7, 0x0fc5:
			bank = 0
		case 0x0fc4, 0x0f3a14, 0x0f3a15, 0x0f3a16, 0x0f3a17, 0x0f3a20, 0x0f3a22:
			other = 0
		}
		in.n = 16
	}
	alone := one && (low == 0x80 || low == 0x81 || low == 0x83 || low == 0x8f || low >= 0xc0 && low <= 0xc7 || low >= 0xd0 || low == 0xfe || low == 0xff) ||
		op == 0x0fba || op == 0x0f00 || op == 0x0f01 || op == 0x0fae || op == 0x0fc7 || two && low >= 0x90 && low < 0xa0 || two && low >= 0x71 && low <= 0x73
	same := direct && reg == rm && bank == other && slices.Contains([]int{0x31, 0x33, 0x29, 0x2b, 0x0fef, 0x0f57, 0x0ffa, 0x0ffb}, op) // clears it
	x87 := one && low >= 0xd8 && low < 0xe0
	if !alone && !same && !overwrites(op) {
		in.reads = append(in.reads, bank+reg)
	}
	readsOnly := op == 0x38 || op == 0x39 || op == 0x3a || op == 0x3b || op == 0x84 || op == 0x85 || op == 0x0f2e || op == 0x0f2f || op == 0x0fa3
	if !alone && !readsOnly && !(one && op < 0x40 && op&2 == 0) { // which change the operand
		in.writes = append(in.writes, bank+reg)
	}
	if one && low >= 0xf6 && low <= 0xf7 && digit >= 4 {
		in.reads, in.writes = append(in.reads, 0), append(in.writes, 0, 2)
	}
	if one && low >= 0xd2 && low <= 0xd3 {
		in.reads = append(in.reads, 1)
	}
	switch {
	case x87 && direct:
	case direct:
		if !same && low != 0xc6 && low != 0xc7 && !(two && low >= 0x90 && low < 0xa0) {
			in.reads = append(in.reads, other+rm)
		}
		if !(readsOnly || loads(op, digit)) || alone && !loads(op, digit) {
			in.writes = append(in.writes, other+rm)
		}
	case op == 0xff && digit == 6:
		in.mem, in.sp = load, -8
	case loads(op, digit):
		in.mem = load
	default:
		in.mem = store
	}
	return in, nil
}

// vectors reports whether a two-byte instruction works on vector registers.
func vectors(op int) bool {
	low := op & 0xff
	if op >= 0x1000 {
		return !(op >= 0x0f38f0 && op <= 0x0f38f7)
	}
	return low >= 0x10 && low < 0x18 || low >= 0x28 && low < 0x30 || low >= 0x50 && low < 0x80 || low == 0xc2 || low >= 0xc4 && low <= 0xc6 || low >= 0xd0
}

// overwrites reports whether an instruction replaces its register without
// looking at what is in it.
func overwrites(op int) bool {
	switch op {
	case 0x63, 0x69, 0x6b, 0x0fb6, 0x0fb7, 0x0fbe, 0x0fbf, 0x0fbc, 0x0fbd, 0x0fb8,
		0x0f2a, 0x0f2c, 0x0f2d, 0x0f5a, 0x0f5b, 0x0f51, 0x0fe6, 0x0f70, 0x0f50, 0x0fd7, 0x0fc5, 0x0f12, 0x0f16:
		return true
	}
	return false
}

// loads reports whether an instruction only reads its operand.
func loads(op, digit int) bool {
	low := op & 0xff
	switch {
	case op < 0x40:
		return op&2 != 0 || op >= 0x38
	case op < 0x100:
		switch op {
		case 0x63, 0x69, 0x6b, 0x84, 0x85, 0x8e, 0xd8, 0xda, 0xdc, 0xde:
			return true
		case 0x80, 0x81, 0x83:
			return digit == 7
		case 0xf6, 0xf7:
			return digit < 2 || digit > 3
		case 0xff:
			return digit > 1
		case 0xd9:
			return digit == 0 || digit == 4 || digit == 5
		case 0xdb, 0xdf:
			return digit == 0 || digit == 5
		case 0xdd:
			return digit == 0
		}
		return false
	case op < 0x1000:
		switch {
		case low >= 0x10 && low <= 0x16:
			return low != 0x11 && low != 0x13
		case low >= 0x28 && low <= 0x2f:
			return low != 0x29 && low != 0x2b
		case low >= 0x40 && low < 0x78:
			return true
		case low == 0x7c, low == 0x7d, low == 0xa3, low == 0xaf, low >= 0xb6 && low <= 0xb8, low >= 0xbc && low <= 0xbf, low == 0xc2, low >= 0xc4 && low <= 0xc6:
			return true
		case low == 0xba:
			return digit == 4
		case low == 0xae:
			return digit == 2
		case low >= 0xd0:
			return low != 0xd6 && low != 0xe7 && low != 0xf7
		}
		return false
	case op < 0x0f3a00:
		return op < 0x0f38f0
	}
	return !(op >= 0x0f3a14 && op <= 0x0f3a19)
}
