package code

// spread returns the unit that a one-byte offset counts in, for the
// instructions with an EVEX prefix that are known, or 0.
func spread(op int, pre byte, wide16 bool, size, vector int) int {
	scalar := map[byte]int{0xf3: 4, 0xf2: 8}[pre]
	switch op {
	case 0x0f10, 0x0f11, 0x0f51, 0x0f58, 0x0f59, 0x0f5c, 0x0f5d, 0x0f5e, 0x0f5f:
		if scalar != 0 {
			return scalar
		}
		return vector
	case 0x0f28, 0x0f29, 0x0f54, 0x0f55, 0x0f56, 0x0f57, 0x0f6f, 0x0f7f, 0x0fdb, 0x0fdf, 0x0feb, 0x0fef:
		return vector
	case 0x0f2a, 0x0f7b:
		if scalar != 0 {
			return size
		}
	case 0x0f2c, 0x0f2d, 0x0f5a, 0x0f78, 0x0f79:
		return scalar
	case 0x0f2e, 0x0f2f:
		if wide16 {
			return 8
		}
		return 4
	case 0x0f6e:
		return size
	case 0x0f7e:
		if pre == 0xf3 {
			return 8
		}
		return size
	case 0x0fd6:
		return 8
	case 0x0f3a0a:
		return 4
	case 0x0f3a0b:
		return 8
	}
	return 0
}

// avx fills in an instruction with a VEX or EVEX prefix that isn't a plain
// move. reg, rm and third are its operands in the order of the encoding.
func avx(in insn, op int, pre byte, direct bool, reg, rm, third, digit int, imm int64) (insn, error) {
	low, scalar := op&0xff, pre != 0
	const (
		unary   = iota + 1 // reg = rm
		binary             // reg = third and rm
		ternary            // reg = reg, third and rm
		compare            // reads reg and rm
		put                // rm = reg
	)
	kind := 0
	regBank, rmBank := Vec, Vec
	switch op >> 8 {
	case 0x0f:
		switch {
		case low == 0x77 && in.n == 16:
			in.upper = true
			return in, nil
		case low >= 0x71 && low <= 0x73 && direct && digit&1 == 0 || low == 0x73 && direct && digit > 1:
			in.reads, in.writes = append(in.reads, Vec+rm), append(in.writes, Vec+third)
			return in, nil
		case low == 0x2e, low == 0x2f:
			kind = compare
		case low == 0x17, low == 0x2b, low == 0xe7:
			kind = put
		case low == 0x2c, low == 0x2d, low == 0x50, low == 0xc5, low == 0xd7, low == 0x78, low == 0x79:
			kind, regBank = unary, 0
		case low == 0x5b, low == 0x70, low == 0xe6, low == 0xf0,
			!scalar && low >= 0x51 && low <= 0x53, !scalar && low == 0x5a, scalar && (low == 0x12 || low == 0x16):
			kind = unary
		case low == 0x2a, low == 0x7b, low == 0xc4:
			kind, rmBank = binary, 0
		case low == 0x12, low >= 0x14 && low <= 0x16, low >= 0x51 && low <= 0x5f, low >= 0x60 && low <= 0x6d,
			low >= 0x74 && low <= 0x76, low == 0x7c, low == 0x7d, low == 0xc2, low == 0xc6, low >= 0xd0 && low != 0xf7 && low != 0xff:
			kind = binary
		}
	case 0x0f38:
		switch {
		case low == 0x0e, low == 0x0f, low == 0x17:
			kind = compare
		case low == 0x13, low >= 0x18 && low <= 0x1e, low >= 0x20 && low <= 0x25, low == 0x2a, low >= 0x30 && low <= 0x35, low == 0x41,
			low >= 0x58 && low <= 0x5a, low == 0x78, low == 0x79:
			kind = unary
		case low <= 0x0d, low == 0x16, low == 0x28, low == 0x29, low == 0x2b, low >= 0x36 && low <= 0x40, low >= 0x45 && low <= 0x47:
			kind = binary
		case low >= 0x96 && low <= 0x9f, low >= 0xa6 && low <= 0xaf, low >= 0xb6 && low <= 0xbf:
			kind = ternary
		case low == 0xf2, low == 0xf5, low == 0xf7:
			kind, regBank, rmBank = binary, 0, 0
		case low == 0xf3 || low == 0xf6: // blsr and such, mulx
			if low == 0xf6 {
				in.reads, in.writes = append(in.reads, 2), append(in.writes, reg)
			}
			in.writes = append(in.writes, third)
			if direct {
				in.reads = append(in.reads, rm)
			} else {
				in.mem = load
			}
			return in, nil
		}
	case 0x0f3a:
		switch {
		case low >= 0x14 && low <= 0x17:
			kind, rmBank = put, 0
		case low == 0x19, low == 0x39:
			kind = put
		case low <= 0x01, low == 0x04, low == 0x05, low == 0x08, low == 0x09:
			kind = unary
		case low == 0x20, low == 0x22:
			kind, rmBank = binary, 0
		case low == 0x02, low == 0x06, low >= 0x0a && low <= 0x0f, low == 0x18, low == 0x21, low == 0x38, low >= 0x40 && low <= 0x42, low == 0x44, low == 0x46:
			kind = binary
		case low >= 0x4a && low <= 0x4c:
			kind = binary
			in.reads = append(in.reads, Vec+int(imm>>4&15))
		case low == 0xf0:
			kind, regBank, rmBank = unary, 0, 0
		}
	}
	if kind == 0 {
		return in, errUnusual
	}
	reg += regBank
	third += regBank
	clears := direct && kind == binary && rm+rmBank == third && (op == 0x0fef || op == 0x0f57 || op == 0x0ffa || op == 0x0ffb)
	if kind == binary || kind == ternary {
		// These keep the upper part of a register that the compiler chose at
		// random. Unoptimised code has saved its arguments by then.
		merges := scalar && (low == 0x2a || low == 0x7b || low == 0x5a || low >= 0x51 && low <= 0x53) || op == 0x0f3a0a || op == 0x0f3a0b
		if !clears && !merges {
			in.reads = append(in.reads, third)
		}
	}
	if kind != unary && kind != binary {
		in.reads = append(in.reads, reg)
	}
	if kind != compare && kind != put {
		in.writes = append(in.writes, reg)
	}
	switch {
	case direct && kind == put:
		in.writes = append(in.writes, rmBank+rm)
	case direct:
		if !clears {
			in.reads = append(in.reads, rmBank+rm)
		}
	case kind == put:
		in.mem = store
	default:
		in.mem = load
	}
	return in, nil
}
