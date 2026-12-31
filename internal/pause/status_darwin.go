package pause

import (
	"syscall"
	"unsafe"
)

func status(pid int) (flags int32, state byte, signal syscall.Signal) {
	const flag, stat, id, xstat = 32, 36, 40, 280 // struct extern_proc: p_flag, p_stat, p_pid, p_xstat
	mib := [4]int32{1, 14, 1, int32(pid)}         // CTL_KERN, KERN_PROC, KERN_PROC_PID
	var b [2048]byte
	n := uintptr(len(b))
	_, _, e := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib)), 4, uintptr(unsafe.Pointer(&b)), uintptr(unsafe.Pointer(&n)), 0, 0)
	if e != 0 || n < xstat+2 || *(*int32)(unsafe.Pointer(&b[id])) != int32(pid) {
		return 0, 0, 0
	}
	return *(*int32)(unsafe.Pointer(&b[flag])), b[stat], syscall.Signal(*(*uint16)(unsafe.Pointer(&b[xstat])))
}

// Stopped reports whether a signal or a debugger has stopped a process.
func Stopped(pid int) bool {
	_, state, _ := status(pid)
	return state == 4 // SSTOP
}

// StoppedBy returns the signal that has stopped a process, or 0.
func StoppedBy(pid int) syscall.Signal {
	if _, state, signal := status(pid); state == 4 {
		return signal
	}
	return 0
}

// Traced reports whether a debugger has attached to a process.
func Traced(pid int) bool {
	flags, _, _ := status(pid)
	return flags&0x800 != 0 // P_TRACED
}
