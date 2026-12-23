package pause

import (
	"encoding/binary"
	"syscall"
)

func native(r *syscall.PtraceRegs) bool { return true }

// restart does nothing yet: on arm64 the kernel decides whether to repeat
// a call before the thread stops.
func restart(r *syscall.PtraceRegs) bool { return false }

// where includes the 16 bytes below the stack pointer, where Go keeps the
// frame record of the current function.
func where(r *syscall.PtraceRegs) (pc, sp, fp uint64) { return r.Pc, r.Sp - 16, r.Regs[29] }

// isCall reports whether the 8 bytes before an address end in a call.
func isCall(b []byte) bool {
	in := binary.LittleEndian.Uint32(b[4:])
	return in>>26 == 0x25 || in&0xfffffc1f == 0xd63f0000 // bl, blr
}
