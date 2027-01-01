package pause

import (
	"encoding/binary"
	"io"
	"runtime"
)

const addressBits = 1<<48 - 1 // the rest may be a signature

// isCall reports whether the 8 bytes before an address end in a call.
func isCall(b []byte) bool {
	in := binary.LittleEndian.Uint32(b[4:])
	return in>>26 == 0x25 || in&0xfffffc1f == 0xd63f0000 || in&0xfefff800 == 0xd63f0800 // bl, blr, blraa and its like
}

// interrupted is only for x86-64: here a jump is one instruction, so no thread
// comes back into the middle of one.
func interrupted(b []byte, i int) (sp, start, end uint64, ok bool) { return 0, 0, 0, false }

// settled reports whether the frame pointer is that of the function that pc is
// in, not its caller's. A function that calls nothing may have none.
func settled(pc uint64, c Functions) bool {
	const addSP, addFP = 0x910003ff, 0x910003fd // add sp, sp, #n; add x29, sp, #n
	is := func(in, want uint32) bool { return in&^(0xfff<<10) == want }
	b := make([]byte, 4)
	if n, _ := c.Mem.ReadAt(b, int64(pc)); n < 4 {
		return false
	}
	if in := binary.LittleEndian.Uint32(b); in == 0xd65f03c0 || in == 0xd50323bf || is(in, addSP) { // ret, autiasp
		return false
	}
	start := c.Plain(pc)
	b = make([]byte, min(pc-start, 32))
	n, _ := c.Mem.ReadAt(b, int64(pc)-int64(len(b)))
	for i := n - 4; i >= 0; i -= 4 {
		in := binary.LittleEndian.Uint32(b[i:])
		if in&0xfe407fff == 0xa8407bfd { // ldp x29, x30
			return false
		} else if in&0x1c000000 == 0x14000000 { // a branch
			break
		}
	}
	b = make([]byte, min(pc-start, 64))
	n, _ = c.Mem.ReadAt(b, int64(start))
	for i := 0; i+4 <= n; i += 4 {
		if is(binary.LittleEndian.Uint32(b[i:]), addFP) {
			return true
		}
	}
	return false
}

// begin returns where the code starts that set up the frame pointer last before pc.
func begin(pc uint64, mem io.ReaderAt) uint64 {
	const far = 1 << 16
	b := make([]byte, far)
	from := (pc - min(pc, far)) &^ 3
	for from < pc { // the page before the code may not be there
		if n, _ := mem.ReadAt(b[:pc-from], int64(from)); uint64(n) == pc-from {
			break
		}
		from = (from + 1<<12) &^ (1<<12 - 1)
	}
	if from >= pc {
		return pc
	}
	i := int(pc-from)&^3 - 4
	for ; i > 0 && binary.LittleEndian.Uint32(b[i:])&0xff8003ff != 0x910003fd; i -= 4 {
	}
	for ; i >= 4 && enters(binary.LittleEndian.Uint32(b[i-4:])); i -= 4 {
	}
	return from + uint64(max(i, 0))
}

// enters reports whether an instruction can be one of those that set up a frame.
func enters(in uint32) bool {
	return in&0xffc07fff == 0xa9807bfd || in&0xffc003e0 == 0xa98003e0 || in&0xffc003e0 == 0x6d8003e0 || // stp to [sp, #-n]!
		in&0xffc003e0 == 0xa90003e0 || in&0xffc003e0 == 0x6d0003e0 || in&0xffc003e0 == 0xf90003e0 || in&0xffe00fe0 == 0xf8000fe0 || // stp, str
		in&0xff8003ff == 0xd10003ff || in&0xffe0ffe0 == 0xcb2063e0 || in&0xffe0ffff == 0xeb2063ff || // sub from sp, cmp sp
		in&0xff800000 == 0xd2800000 || in&0xff800000 == 0xf2800000 || in&0xff00001f == 0x54000001 || // mov, movk, b.ne
		in == 0xd503233f || in&0xffffff1f == 0xd503241f // paciasp, bti
}

// above returns how much of a call's frame is above its return address. gcc puts
// the frame pointer at the bottom of a frame, and what it must protect below that.
func above(start uint64, mem io.ReaderAt) (size uint64, ok bool) {
	b := make([]byte, 80)
	n, _ := mem.ReadAt(b, int64(start))
	var has [32]int64
	frame, link := int64(0), int64(-1)
	for ; n >= 4; b, n = b[4:], n-4 {
		in := binary.LittleEndian.Uint32(b)
		d, r := in&31, in>>16&31
		imm := int64(in >> 10 & 0xfff)
		if in&(1<<22) != 0 {
			imm <<= 12
		}
		switch {
		case in&0xffc07fff == 0xa9807bfd: // stp x29, x30, [sp, #-n]!
			frame, link = frame-int64(int32(in<<10)>>25)*8, 0
		case in&0xffc07fff == 0xa9007bfd: // stp x29, x30, [sp, #n]
			link = int64(in>>15&63) * 8
		case in&0xffc003e0 == 0xa98003e0, in&0xffc003e0 == 0x6d8003e0: // stp of others
			frame -= int64(int32(in<<10)>>25) * 8
		case in&0xffe00fe0 == 0xf8000fe0: // str x, [sp, #-n]!
			frame -= int64(int32(in<<11) >> 23)
		case in&0xff8003ff == 0x910003fd && link >= 0: // add x29, sp, #n
			if over := frame - link - 16; over >= 0 {
				return uint64(over), true
			}
			return 0, false
		case in&0xff8003ff == 0xd10003ff: // sub sp, sp, #n
			frame += imm
		case in&0xffe0ffff == 0xcb2063ff: // sub sp, sp, x
			frame += has[r]
		case in&0xffe0ffe0 == 0xcb2063e0: // sub x, sp, x
			has[d] = frame + has[r]
		case in&0xffe0ffff == 0xeb2063ff: // cmp sp, x, at the end of a loop
			frame = has[r]
		case in&0xff800000 == 0xd2800000: // mov
			has[d] = int64(in>>5&0xffff) << (in >> 21 & 3 * 16)
		case in&0xff800000 == 0xf2800000: // movk
			has[d] |= int64(in>>5&0xffff) << (in >> 21 & 3 * 16)
		case !enters(in):
			return 0, runtime.GOOS == "darwin" // clang has it at the top
		}
	}
	return 0, runtime.GOOS == "darwin"
}

// saves reports whether a function saves registers of its caller, to use them
// itself.
func saves(start uint64, mem io.ReaderAt) bool {
	b := make([]byte, 96)
	n, _ := mem.ReadAt(b, int64(start))
	for ; n >= 4; b, n = b[4:], n-4 {
		in := binary.LittleEndian.Uint32(b)
		one, two := in&0xffc003e0 == 0xf90003e0, in&0xffc003e0 == 0xa90003e0      // str x, [sp, #n]; stp x, x, [sp, #n]
		if r := in & 31; in == 0xd4200000 || (one || two) && r >= 19 && r <= 28 { // or a breakpoint
			return true
		}
	}
	return false
}
