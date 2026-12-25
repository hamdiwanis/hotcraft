package session

import (
	"syscall"
	"unsafe"
)

func traced(pid int) bool {
	const flags, id, traced = 32, 40, 0x800 // struct extern_proc: p_flag, p_pid, P_TRACED
	mib := [4]int32{1, 14, 1, int32(pid)}   // CTL_KERN, KERN_PROC, KERN_PROC_PID
	var b [2048]byte
	n := uintptr(len(b))
	_, _, e := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib)), 4, uintptr(unsafe.Pointer(&b)), uintptr(unsafe.Pointer(&n)), 0, 0)
	return e == 0 && n > id+4 && *(*int32)(unsafe.Pointer(&b[id])) == int32(pid) && *(*int32)(unsafe.Pointer(&b[flags]))&traced != 0
}
