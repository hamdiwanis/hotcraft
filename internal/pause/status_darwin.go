package pause

import (
	"syscall"
	"unsafe"
)

func status(pid int) (flags int32, state byte) {
	const flag, stat, id = 32, 36, 40     // struct extern_proc: p_flag, p_stat, p_pid
	mib := [4]int32{1, 14, 1, int32(pid)} // CTL_KERN, KERN_PROC, KERN_PROC_PID
	var b [2048]byte
	n := uintptr(len(b))
	_, _, e := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib)), 4, uintptr(unsafe.Pointer(&b)), uintptr(unsafe.Pointer(&n)), 0, 0)
	if e != 0 || n <= id+4 || *(*int32)(unsafe.Pointer(&b[id])) != int32(pid) {
		return 0, 0
	}
	return *(*int32)(unsafe.Pointer(&b[flag])), b[stat]
}

// Stopped reports whether a signal or a debugger has stopped a process.
func Stopped(pid int) bool {
	_, state := status(pid)
	return state == 4 // SSTOP
}

// Traced reports whether a debugger has attached to a process.
func Traced(pid int) bool {
	flags, _ := status(pid)
	return flags&0x800 != 0 // P_TRACED
}
