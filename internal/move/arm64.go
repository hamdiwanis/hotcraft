package move

import (
	"cmp"
	"maps"
	"math"
	"slices"
)

// On arm64, the bits of regs.g are x0 to x30 and the stack pointer.
const (
	x29, x30, sp64 = 29, 30, 31
)

// volatileArm are the registers that a call may change: x0 to x18 and x30.
// Of v8 to v15, it must keep the lower halves.
var volatileArm = regs{g: 1<<19 - 1 | 1<<x30 | flags, v: 0xffff00ff}

func sext(v uint32, bits uint) int64 { return int64(int32(v<<(32-bits)) >> (32 - bits)) }

func decodeArm64(b []byte, off int) (ins, error) {
	in := ins{off: off, n: 4, to: -1}
	if off+4 > len(b) {
		return in, errDecode
	}
	w := le.Uint32(b[off:])
	rd, rn, rm, ra := int(w&31), int(w>>5&31), int(w>>16&31), int(w>>10&31)
	// x is a general register where 31 means zero, xsp one where it is sp.
	x := func(r int) regs {
		if r == 31 {
			return regs{}
		}
		return gpr(r)
	}
	uses := func(r ...regs) {
		for _, r := range r {
			in.use = in.use.or(r)
		}
	}
	defs := func(r ...regs) {
		for _, r := range r {
			in.def = in.def.or(r)
		}
	}
	frame := func(off int64, size int64, a access) {
		s := &slot{sp: rn == sp64, off: off, size: size, access: a}
		if rn == sp64 || rn == x29 {
			in.frame = s
		} else {
			in.mem, in.base = s, rn
		}
	}
	mask := uint32(0) // of what isn't part of the key
	switch {
	case w>>26&31 == 5: // b, bl
		mask = 0x3ffffff
		if in.flow = jump; w>>31 == 1 {
			in.flow = call
			defs(volatileArm)
		} else {
			in.to = off + int(sext(w, 26))*4
		}
	case w>>24 == 0x54 && w&0x10 == 0: // b.cond
		in.flow, in.to, mask = branch, off+int(sext(w>>5, 19))*4, 0x7ffff<<5
		uses(flagReg)
	case w>>25&0x3f == 0x1a: // cbz, cbnz
		in.flow, in.to, mask = branch, off+int(sext(w>>5, 19))*4, 0x7ffff<<5
		uses(x(rd))
	case w>>25&0x3f == 0x1b: // tbz, tbnz
		in.flow, in.to, mask = branch, off+int(sext(w>>5, 14))*4, 0x3fff<<5
		uses(x(rd))
	case w>>25 == 0x6b: // br, blr, ret and their signed forms
		uses(x(rn))
		switch w >> 21 & 7 {
		case 0:
			in.flow = computed
		case 1:
			in.flow = call
			defs(volatileArm)
		case 2:
			in.flow = ret
		default:
			in.odd = true
		}
	case w>>21 == 0x6a1 || w>>21 == 0x6a2 || w>>16 == 0: // brk, hlt, udf
		in.flow = stop
	case w>>12 == 0xd5032: // hints: nop, bti, pac
	case w>>12 == 0xd5033: // barriers
	case w>>20 == 0xd53: // mrs
		defs(x(rd))
	case w>>24&0x1f == 0x10: // adr, adrp
		defs(x(rd))
	case w>>23&0x3f == 0x22: // add, sub: immediate
		v := int64(w >> 10 & 0xfff)
		if w>>22&1 == 1 {
			v <<= 12
		}
		if w>>30&1 == 1 {
			v = -v
		}
		uses(gpr(rn))
		if w>>29&1 == 1 {
			defs(flagReg, x(rd))
			break
		}
		defs(gpr(rd))
		switch {
		case rd == sp64 && rn == sp64:
			in.sp, mask, in.key = v, 0x3fffff<<10|1<<30, "frame "
		case rd == sp64:
			in.spSet = true
		case rd == x29:
			frame(v, 0, addr)
			mask = 0x3fff << 10
		default:
			if frame(v, 0, addr); in.frame != nil {
				mask = 0x1fff<<10 | 1<<30
			}
		}
	case w>>23&0x3f == 0x24: // and, orr, eor: immediate
		uses(x(rn))
		if w>>29&3 == 3 {
			defs(flagReg, x(rd))
		} else if in.spSet = rd == sp64; !in.spSet {
			defs(gpr(rd))
		}
	case w>>23&0x3f == 0x25: // movn, movz, movk
		if w>>29&3 == 3 {
			uses(x(rd))
		}
		defs(x(rd))
	case w>>23&0x3f == 0x26: // sbfm, bfm, ubfm
		if uses(x(rn)); w>>29&3 == 1 {
			uses(x(rd))
		}
		defs(x(rd))
	case w>>23&0x3f == 0x27: // extr
		uses(x(rn), x(rm))
		defs(x(rd))
	case w>>24&0x1f == 0x0a: // logical: registers
		uses(x(rn), x(rm))
		defs(x(rd))
		if w>>29&3 == 3 {
			defs(flagReg)
		}
	case w>>24&0x1f == 0x0b: // add, sub: registers
		uses(x(rm), x(rn))
		if w>>21&1 == 1 { // extended: 31 is sp
			uses(gpr(rn))
			if rn == sp64 {
				in.odd = true // an address in a frame that is too large for an immediate
			}
			if w>>29&1 == 0 {
				in.spSet = rd == sp64
				defs(gpr(rd))
			}
		} else {
			defs(x(rd))
		}
		if w>>29&1 == 1 {
			defs(flagReg, x(rd))
		}
	case w>>21&0xff == 0xd0: // adc, sbc
		uses(x(rn), x(rm), flagReg)
		defs(x(rd), flagReg)
	case w>>21&0xff == 0xd2: // ccmp
		if uses(x(rn), flagReg); w>>11&1 == 0 {
			uses(x(rm))
		}
		defs(flagReg)
	case w>>21&0xff == 0xd4: // csel, cset
		uses(x(rn), x(rm), flagReg)
		defs(x(rd))
	case w>>21&0xff == 0xd6: // udiv, shifts, rbit, clz
		if uses(x(rn)); w>>30&1 == 0 {
			uses(x(rm))
		}
		defs(x(rd))
	case w>>24&0x1f == 0x1b: // madd, umulh
		uses(x(rn), x(rm), x(ra))
		defs(x(rd))
	case w>>24&0x5f == 0x1e && w>>21&1 == 1: // floating point, one value
		switch {
		case w>>10&63 == 0: // between general and floating-point registers
			op := w >> 16 & 7
			if op == 2 || op == 3 || op == 7 {
				uses(x(rn))
				defs(xmm(rd))
			} else {
				uses(xmm(rn))
				defs(x(rd))
			}
		case w>>10&15 == 8: // compare
			if uses(xmm(rn)); w>>3&1 == 0 {
				uses(xmm(rm))
			}
			defs(flagReg)
		case w>>10&7 == 4: // immediate
			defs(xmm(rd))
		case w>>10&31 == 16: // one source
			uses(xmm(rn))
			defs(xmm(rd))
		case w>>10&3 == 2:
			uses(xmm(rn), xmm(rm))
			defs(xmm(rd))
		case w>>10&3 == 3:
			uses(xmm(rn), xmm(rm), flagReg)
			defs(xmm(rd))
		default:
			uses(xmm(rn), xmm(rm), flagReg)
			defs(flagReg)
		}
	case w>>24&0x5f == 0x1e: // floating point, to and from fixed point
		if w>>17&3 == 1 {
			uses(x(rn))
			defs(xmm(rd))
		} else {
			uses(xmm(rn))
			defs(x(rd))
		}
	case w>>24&0x5f == 0x1f: // fmadd
		uses(xmm(rn), xmm(rm), xmm(ra))
		defs(xmm(rd))
	case w>>19&0x3ff == 0x1e0 && w>>10&1 == 1: // movi and other immediates
		if w>>12&1 == 1 && w>>14&3 != 3 {
			uses(xmm(rd))
		}
		defs(xmm(rd))
	case w>>25&7 == 7: // vectors
		if w>>21&0xff == 0x70 && w>>10&1 == 1 && w>>29&1 == 0 { // one element
			switch w >> 11 & 15 {
			case 0: // dup
				uses(xmm(rn))
			case 1:
				uses(x(rn))
			case 3: // ins
				uses(x(rn), xmm(rd))
			default: // smov, umov
				uses(xmm(rn))
				defs(x(rd))
				return in, nil
			}
			defs(xmm(rd))
			break
		}
		switch {
		case w>>21&0xff == 0x75 && rn == rm && w>>10&63 == 7: // mov
			uses(xmm(rn))
		case w>>17&0x1f == 0x10 && w>>10&3 == 2: // two registers
			uses(xmm(rn))
		default:
			uses(xmm(rn), xmm(rm), xmm(rd))
		}
		defs(xmm(rd))
	case w>>27&7 == 5: // ldp, stp
		vec, mode := w>>26&1 == 1, w>>23&3
		scale := int64(4)
		switch {
		case vec:
			scale = 4 << (w >> 30)
		case w>>30 == 2:
			scale = 8
		}
		v := sext(w>>15, 7) * scale
		two := regs{}
		if vec {
			two = xmm(rd).or(xmm(ra))
		} else {
			two = x(rd).or(x(ra))
		}
		uses(gpr(rn))
		a := write
		if w>>22&1 == 1 {
			a = read
			defs(two)
		} else {
			uses(two)
		}
		if mode == 1 { // the register changes afterwards
			frame(0, 2*scale, a)
		} else {
			frame(v, 2*scale, a)
		}
		if mode&1 == 1 {
			in.back(rn, v)
		}
		if mask = 0x7f << 15; in.frame == nil {
			mask = 0
		}
	case w>>27&7 == 7: // ldr, str
		vec, size := w>>26&1 == 1, w>>30
		opc := w >> 22 & 3
		scale := uint(size)
		load := opc != 0
		if vec {
			if load = opc&1 == 1; opc&2 != 0 {
				scale = 4
			}
		}
		if !vec && size == 3 && opc == 2 && (w>>24&1 == 1 || w>>21&1 == 0 || w>>10&3 == 2) {
			break // prfm
		}
		uses(gpr(rn))
		rt := x(rd)
		if vec {
			rt = xmm(rd)
		}
		a := write
		if load {
			a = read
			defs(rt)
		} else {
			uses(rt)
		}
		n := int64(1) << scale
		switch {
		case w>>24&1 == 1:
			frame(int64(w>>10&0xfff)<<scale, n, a)
			mask = 0xfff << 10
		case w>>21&1 == 1:
			if w>>10&3 != 2 { // atomics
				uses(x(rm), rt)
				defs(rt)
				frame(0, n, read|write)
				break
			}
			uses(x(rm))
			frame(0, 0, a)
			cmp.Or(in.frame, in.mem).index = true
		default:
			v := sext(w>>12, 9)
			switch w >> 10 & 3 {
			case 0, 2:
				frame(v, n, a)
			case 1:
				frame(0, n, a)
				in.back(rn, v)
			case 3:
				frame(v, n, a)
				in.back(rn, v)
			}
			mask = 0x1ff << 12
		}
		if in.frame == nil {
			mask = 0
		}
	case w>>24&0x3f == 0x18 || w>>24&0x3f == 0x1c: // ldr: literal
		if w>>26&1 == 1 {
			defs(xmm(rd))
		} else {
			defs(x(rd))
		}
	case w>>24&0x3f == 0x08: // exclusive loads and stores
		uses(gpr(rn), x(rd), x(rm), x(ra))
		if w>>22&1 == 1 {
			in.use = gpr(rn)
			defs(x(rd))
			if w>>21&1 == 1 && w>>23&1 == 0 {
				defs(x(ra))
			}
		} else if w>>23&1 == 0 {
			defs(x(rm)) // whether it worked
		}
		frame(0, 0, read|write)
	default:
		in.odd = true
	}
	var k [4]byte
	le.PutUint32(k[:], canonical(w&^mask, &in))
	in.key += string(k[:])
	return in, nil
}

// canonical gives an access of the frame one form: clang takes the register and
// the kind of offset that reach the place, which depends on the frame's size.
func canonical(w uint32, in *ins) uint32 {
	if in.frame == nil || in.sp != 0 || in.def.g&gpr(sp64).g != 0 {
		return w
	}
	if w>>27&7 == 7 && w>>24&1 == 0 && w>>21&1 == 0 && w>>10&3 == 0 {
		w |= 1 << 24
	}
	return w &^ (31 << 5)
}

// back notes that an instruction writes its address back to the register.
func (in *ins) back(r int, by int64) {
	in.def = in.def.or(gpr(r))
	if r == sp64 {
		in.sp = by
	}
}

// bases finds the places in the frame that code reaches through another
// register: clang keeps the address of a place in one if the frame is too large
// for the offsets of its instructions, and may store it in the frame too.
func (f *Func) bases() {
	kept := map[int64]int64{} // what a place has the address of
	for range 8 {
		again := f.through(kept)
		if maps.Equal(again, kept) {
			return
		}
		kept = again
	}
	f.through(nil)
}

// join adds to an instruction those after it that belong to it: gcc puts the
// size of a large frame into a register first, and takes two to get the address
// of a far place. Loosen makes three of each access.
func (f *Func) join(in *ins) {
	word := func(n int) uint32 {
		if at := in.off + 4*n; at+4 <= len(f.Code) {
			return le.Uint32(f.Code[at:])
		}
		return 0
	}
	w, n := word(0), 1
	rd, rn := w&31, w>>5&31
	switch {
	case w&0xffc00000 == 0x91400000 && rd != 31 && in.frame != nil && word(1)&0xffc003ff == 0x91000000|rd<<5|rd: // add, add
		in.frame.off += int64(word(1) >> 10 & 0xfff)
		in.n, in.loose = 8, true
		if rd != 16 {
			return
		}
		far, err := decodeArm64(f.Code, in.off+8)
		if err != nil || far.mem == nil || far.base != 16 || far.mem.off != 0 || far.mem.index || far.mem.access == addr || far.def.g&gpr(16).g != 0 {
			return
		}
		s := *far.mem
		s.sp, s.off = rn == 31, in.frame.off
		far.off, far.n, far.loose, far.frame, far.mem = in.off, 12, true, &s, nil
		far.use, far.def = far.use.minus(gpr(16)).or(in.use), far.def.or(gpr(16))
		*in = far
	case w&0xff800000 == 0xd2800000: // mov, or mov and movk
		v := int64(w>>5&0xffff) << (w >> 21 & 3 * 16)
		if k := word(1); k&0xffe0001f == 0xf2a00000|rd {
			v, n = v|int64(k>>5&0xffff)<<16, 2
		}
		switch word(n) {
		case 0xcb2063ff | rd<<16:
			v = -v
		case 0x8b2063ff | rd<<16:
		default:
			return
		}
		*in = ins{off: in.off, n: 4*n + 4, to: -1, sp: v, use: gpr(sp64), def: gpr(sp64).or(gpr(int(rd))), key: "frame"}
	}
}

// stretch writes the offset from the stack pointer into the code of an access
// that has room for it.
func (f *Func) stretch(at int, off int64) error {
	if off < 0 || off >= 1<<24 {
		return errFrame
	}
	first, second := le.Uint32(f.Code[at:]), le.Uint32(f.Code[at+4:])
	le.PutUint32(f.Code[at:], first&^(0xfff<<10|31<<5)|uint32(off>>12)<<10|31<<5)
	le.PutUint32(f.Code[at+4:], second&^(0xfff<<10)|uint32(off&0xfff)<<10)
	return nil
}

func (f *Func) through(kept map[int64]int64) map[int64]int64 {
	type written struct{ at, size, to int64 }
	var writes []written
	var passed []int64
	const other = math.MinInt64
	for _, b := range f.blocks {
		has := map[int]int64{}
		for i := max(b.from, f.setup); i < b.to; i++ {
			in, w := &f.ins[i], le.Uint32(f.Code[f.ins[i].end()-4:])
			rd, rm := int(w&31), int(w>>16&31)
			if in.mem != nil {
				in.frame = nil
				if base, ok := has[in.base]; ok {
					s := *in.mem
					if s.off += base; f.hasFP {
						s.off -= f.fp
					} else if s.sp = f.known[i]; s.sp {
						s.off -= f.sp[i]
					}
					in.frame = &s
				}
			}
			at, s, ok := f.slot(i)
			set, to := -1, int64(0)
			switch {
			case ok && s.access == addr && !s.index:
				set, to = rd, at
				passed = append(passed, at)
			case ok && w>>22&0x3f8 == 0x3e0 && s.access == read && !s.index: // ldr, ldur: 8 bytes
				if to, ok = kept[at]; ok {
					set = rd
				}
			case w&^(31<<16|31) == 0xaa0003e0: // mov
				if to, ok = has[rm]; ok {
					set = rd
				}
			}
			if at, s, ok := f.slot(i); ok && s.access&write != 0 {
				v, known := has[rd]
				if !known || w>>22&0x3f8 != 0x3e0 || s.access != write {
					v = other
				}
				writes = append(writes, written{at, cmp.Or(s.size, 1<<20), v})
			}
			for r := range has {
				if !in.def.and(gpr(r)).empty() {
					delete(has, r)
				}
			}
			if set >= 0 {
				has[set] = to
			}
			if in.loose && in.n == 12 {
				has[16] = at
			}
		}
	}
	out := map[int64]int64{}
	for _, w := range writes {
		if w.to != other && !slices.Contains(passed, w.at) && !slices.ContainsFunc(f.vars, func(v *variable) bool { return f.has(v, w.at) }) && !slices.ContainsFunc(writes, func(o written) bool {
			return o.at < w.at+8 && w.at < o.at+o.size && (o.at != w.at || o.to != w.to)
		}) {
			out[w.at] = w.to
		}
	}
	return out
}
