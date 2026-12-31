package pause

import (
	"encoding/binary"
	"io"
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
	b = make([]byte, min(pc-start, 64))
	n, _ := c.Mem.ReadAt(b, int64(start))
	for i := 0; i+4 <= n; i += 4 {
		if is(binary.LittleEndian.Uint32(b[i:]), addFP) {
			return true
		}
	}
	return false
}

// saves reports whether a function saves registers of its caller, to use them
// itself.
func saves(start uint64, mem io.ReaderAt) bool {
	b := make([]byte, 48)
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
