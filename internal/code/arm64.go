package code

// probes reports whether clang's code at an offset calls the Mac function that
// touches a large frame, whose size is in x9. It keeps all other registers.
func probes(code []byte, at int) bool {
	if at < 12 || at+4 > len(code) || le.Uint32(code[at:]) != 0xd63f0200 { // blr x16
		return false
	}
	set := le.Uint32(code[at-12:])
	return set&0x1f == 9 && set>>23&0x3f == 0x25 && le.Uint32(code[at-8:])&0x9f00001f == 0x90000010 && le.Uint32(code[at-4:])&0xffc003ff == 0xf9400210
}

// arm64 decodes an arm64 instruction. What it doesn't know about, it takes for
// something that reads and changes its operands.
func arm64(b []byte) (insn, error) {
	in := insn{size: 4, base: noReg, from: noReg, to: noReg}
	if len(b) < 4 {
		return in, errUnusual
	}
	w := le.Uint32(b)
	d, n, m, a := int(w&31), int(w>>5&31), int(w>>16&31), int(w>>10&31)
	wide := w>>31 == 1
	in.n = 4
	if wide {
		in.n = 8
	}
	read := func(rs ...int) {
		for _, r := range rs {
			if r != 31 {
				in.reads = append(in.reads, r)
			}
		}
	}
	write := func(r int) {
		if r != 31 {
			in.writes = append(in.writes, r)
		}
	}
	base := func(r int) {
		switch in.base = r; r {
		case 31:
			in.base = sp
		case 29:
			in.base = fp
		}
	}

	switch {
	case w&0xfffff01f == 0xd503201f: // hints
	case w&0x7c000000 == 0x14000000:
		in.flow, in.jump = jump, int64(int32(w<<6)>>6)*4
		if wide {
			in.flow = call
		}
	case w&0xff000000 == 0x54000000, w&0x7e000000 == 0x34000000:
		in.flow, in.jump, in.cond = jump, int64(int32(w<<8)>>13)*4, true
		if w&0xff000000 != 0x54000000 {
			read(d)
		}
	case w&0x7e000000 == 0x36000000:
		in.flow, in.jump, in.cond = jump, int64(int32(w<<13)>>18)*4, true
		read(d)
	case w&0xfe000000 == 0xd6000000:
		in.flow = jump
		if w>>21&15 == 1 {
			in.flow = call
		}
		if in.ret = w>>21&15 == 2; !in.ret {
			read(n)
		}
	case w&0xff000000 == 0xd4000000:
		in.flow = jump
	case w&0xff200000 == 0xd5200000: // mrs
		write(d)
	case w&0xff000000 == 0xd5000000:
		read(d)

	case w&0x1f000000 == 0x10000000: // adr, adrp
		write(d)
	case w&0x1f800000 == 0x11000000 && w>>29&1 == 0: // add, sub
		v := int64(w >> 10 & 0xfff)
		if w>>22&1 == 1 {
			v <<= 12
		}
		if w>>30&1 == 1 {
			v = -v
		}
		switch {
		case d == 31 && n == 31:
			in.sp = v
		case d == 31:
			in.lost = true
		case d == 29 && n == 31:
			in.frame, in.off = true, v
		case n == 31 || n == 29:
			in.mem, in.off = address, v
			base(n)
			write(d)
		default:
			read(n)
			write(d)
		}
	case w&0x1f800000 == 0x11000000: // compares
		read(n)
		write(d)
	case w&0x1f800000 == 0x12800000: // movn, movz, movk
		v, at := uint64(w>>5&0xffff), w>>21&3*16
		switch in.set, in.known = int64(v<<at), w>>29&3 == 2; w >> 29 & 3 {
		case 3:
			in.part = at + 1
			read(d)
		case 0:
			in.known = false
		}
		write(d)
	case w&0xfffffc00 == 0xb3407c00, w&0xfffffc00 == 0xb3607c00: // half of a register gets the lower half of another one
		in.from, in.to, in.n, in.half = n, d, 4, 1+int(w>>21&1)
	case w&0xfffffc00 == 0x33007c00:
		in.from, in.to = n, d
	case w&0x1c000000 == 0x10000000: // other immediates
		if w&0x1f800000 == 0x13000000 && w>>29&3 == 1 {
			read(d)
		}
		read(n)
		if w&0x1f800000 == 0x13800000 {
			read(m)
		}
		if w&0x1f800000 == 0x12000000 && d == 31 && w>>29&3 != 3 {
			in.lost = true
		}
		write(d)

	case w&0x7fe0ffe0 == 0x2a0003e0: // mov
		if m == 31 {
			write(d)
			break
		}
		if d != 31 {
			in.from, in.to = m, d
		}
	case w&0x1f200000 == 0x0b200000 && w>>29&1 == 0 && (d == 31 || n == 31):
		read(m)
		switch {
		case w&0xbfe0ffff == 0x8b2063ff && m != 31: // the stack pointer moves by what is in a register
			in.by, in.down = m+1, w>>30&1 == 1
		case d == 31:
			in.lost = true
		default:
			write(d)
		}
	case w&0x0e000000 == 0x0a000000:
		read(n, m)
		if w&0x1f000000 == 0x1b000000 {
			read(a)
		}
		write(d)

	case w&0x3b000000 == 0x39000000, w&0x3b200000 == 0x38000000, w&0x3b200c00 == 0x38200800: // one register
		scale, opc, vec := w>>30, w>>22&3, w>>26&1 == 1
		if vec && opc&2 != 0 {
			scale = 4
		}
		in.mem = store
		if opc&1 == 1 || !vec && opc != 0 {
			in.mem = load
		}
		in.n = 1 << scale
		if vec {
			in.regs = []int{Vec + d}
		} else if d != 31 {
			in.regs = []int{d}
		}
		if !vec && scale == 3 && opc == 2 {
			return insn{size: 4, base: noReg, from: noReg, to: noReg}, nil // prefetch
		}
		base(n)
		switch {
		case w>>24&1 == 1:
			in.off = int64(w>>10&0xfff) << scale
		case w>>21&1 == 1:
			read(m)
			in.some, in.at = true, m+1
		default:
			in.off = int64(int32(w<<11) >> 23)
			switch w >> 10 & 3 {
			case 1: // the base moves afterwards
				if n == 31 {
					in.sp = in.off
				} else {
					write(n)
				}
				in.off = 0
			case 3:
				if n != 31 {
					return in, errUnusual
				}
				in.push, in.sp, in.off = true, in.off, 0
			}
		}
	case w&0x3a000000 == 0x28000000: // a pair
		scale, vec := 2+w>>31, w>>26&1 == 1
		bank := 0
		if vec {
			scale, bank = 2+w>>30, Vec
		}
		off := int64(int32(w<<10)>>25) << scale
		base(n)
		in.n = 1 << scale
		in.mem = store
		if w>>22&1 == 1 {
			in.mem = load
		}
		in.regs = []int{bank + d, bank + a} // xzr counts as a register of its own
		switch w >> 23 & 3 {
		case 1:
			if n != 31 {
				return in, errUnusual
			}
			in.sp = off
		case 3:
			if n != 31 {
				return in, errUnusual
			}
			in.push, in.sp = true, off
		default:
			in.off = off
		}
	case w&0x0a000000 == 0x08000000: // atomic and other special accesses
		read(d, a, m)
		write(d)
		write(a)
		write(m)
		base(n)
		in.mem = store

	case w&0x5f000000 == 0x1e000000 && w>>21&1 == 1: // floating point
		kind := w >> 10 & 63
		size := 4
		if w>>22&3 == 1 {
			size = 8
		}
		op := w >> 16 & 31
		switch {
		case w&0x5f3ffc00 == 0x1e204000: // fmov
			in.from, in.to, in.n = Vec+n, Vec+d, size
		case kind == 0 && (op == 6 || op == 7) && (size == 8) == wide:
			in.n = size
			if op == 6 {
				in.from, in.to = Vec+n, d
			} else {
				in.from, in.to = n, Vec+d
			}
			if d == 31 && op == 6 || n == 31 && op == 7 {
				in.from, in.to = noReg, noReg
				if op == 7 {
					in.writes = append(in.writes, Vec+d)
				}
			}
		case kind == 0 && (op&7 == 2 || op&7 == 3): // from an integer
			read(n)
			in.writes = append(in.writes, Vec+d)
		case kind == 0:
			in.reads = append(in.reads, Vec+n)
			write(d)
		case kind&7 == 4: // an immediate
			in.writes = append(in.writes, Vec+d)
		case kind&31 == 16: // one operand
			in.reads, in.writes = append(in.reads, Vec+n), append(in.writes, Vec+d)
		case kind&15 == 8: // a comparison
			in.reads = append(in.reads, Vec+n)
			if w&8 == 0 {
				in.reads = append(in.reads, Vec+m)
			}
		default:
			in.reads, in.writes = append(in.reads, Vec+n, Vec+m), append(in.writes, Vec+d)
		}
	case w&0x5f000000 == 0x1f000000:
		in.reads, in.writes = append(in.reads, Vec+n, Vec+m, Vec+a), append(in.writes, Vec+d)
	case w&0xbfe0fc00 == 0x0ea01c00 && n == m: // mov of a vector
		in.reads, in.writes = append(in.reads, Vec+n), append(in.writes, Vec+d)
	case w&0x9f800400 == 0x0f000400 && w>>19&15 != 0: // a shift by an immediate
		in.reads, in.writes = append(in.reads, Vec+n), append(in.writes, Vec+d)
		if w>>29&1 == 1 || w>>12&1 == 1 || w>>15&1 == 1 && w>>30&1 == 1 { // some add to the register, or keep a part of it
			in.reads = append(in.reads, Vec+d)
		}
	case w&0x9f800000 == 0x0f000000: // a vector of immediates
		in.writes = append(in.writes, Vec+d)
	case w&0x0e3e0c00 == 0x0e200800: // one operand
		in.reads, in.writes = append(in.reads, Vec+n), append(in.writes, Vec+d)
	case w&0x0e000000 == 0x0e000000:
		in.reads, in.writes = append(in.reads, Vec+n, Vec+m, Vec+d), append(in.writes, Vec+d)
		write(d)
	default:
		return in, errUnusual
	}
	return in, nil
}
