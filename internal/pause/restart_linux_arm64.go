package pause

import "syscall"

func native(r *syscall.PtraceRegs) bool { return true }

// restart does nothing yet: on arm64 the kernel decides whether to repeat
// a call before the thread stops.
func restart(r *syscall.PtraceRegs) bool { return false }
