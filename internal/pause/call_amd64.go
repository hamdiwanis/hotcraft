package pause

import (
	"bytes"
	"io"
)

const addressBits = ^uint64(0)

// isCall reports whether the 8 bytes before an address end in a call.
func isCall(b []byte) bool {
	if b[3] == 0xe8 {
		return true // call rel32
	}
	for n := 2; n <= 7; n++ { // call through a register or memory
		if o := b[8-n:]; o[0] == 0xff && o[1]>>3&7 == 2 {
			return true
		}
	}
	return false
}

// settled reports whether the frame pointer is that of the function that pc is
// in, not its caller's.
func settled(pc uint64, c Functions) bool {
	b := make([]byte, 1)
	if n, _ := c.Mem.ReadAt(b, int64(pc)); n == 0 || b[0] == 0xc3 { // ret
		return false
	}
	start := c.Plain(pc)
	b = make([]byte, min(pc-start, 48))
	n, _ := c.Mem.ReadAt(b, int64(start))
	return bytes.Contains(b[:n], []byte{0x48, 0x89, 0xe5}) // mov rbp, rsp
}

// saves reports whether a function saves registers of its caller, to use them
// itself.
func saves(start uint64, mem io.ReaderAt) bool {
	b := make([]byte, 16)
	n, _ := mem.ReadAt(b, int64(start))
	i := bytes.Index(b[:n], []byte{0x48, 0x89, 0xe5}) // mov rbp, rsp
	if i < 0 || i+5 > n {
		return true
	}
	b = b[i+3:]
	return b[0] == 0xcc || b[0] == 0x53 || b[0] == 0x41 && b[1]&0xf8 == 0x50 // a breakpoint, push rbx, push r8 to r15
}
