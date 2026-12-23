package pause

import "syscall"

// native reports whether these are the registers of an x86-64 thread. Under
// an emulator such as Rosetta they are another CPU's, in the wrong places.
func native(r *syscall.PtraceRegs) bool { return r.Cs == 0x33 }

// restart makes a thread repeat the system call that stopping it
// interrupted. The kernel does so on its own for most calls, such as poll
// and nanosleep, with the time that was left. A few return EINTR instead
// (see signal(7)); a timeout given to one of those starts anew.
//
// ERESTARTNOHAND is what the kernel uses inside for a call that must return
// EINTR if a signal handler runs and be repeated otherwise. A stopped thread
// hasn't made that choice yet. Leaving it to the kernel means that a signal
// arriving at any moment still ends the call, as the program expects.
func restart(r *syscall.PtraceRegs) bool {
	const restartNoHand = 514
	if int64(r.Rax) != -int64(syscall.EINTR) || int64(r.Orig_rax) < 0 || !restartable[r.Orig_rax] {
		return false
	}
	r.Rax = ^uint64(restartNoHand - 1)
	return true
}

// restartable are the calls that did nothing yet when they return EINTR.
// close and connect are not among them.
var restartable = map[uint64]bool{
	syscall.SYS_EPOLL_WAIT:      true,
	syscall.SYS_EPOLL_PWAIT:     true,
	441:                         true, // epoll_pwait2
	syscall.SYS_SEMOP:           true,
	syscall.SYS_SEMTIMEDOP:      true,
	syscall.SYS_RT_SIGTIMEDWAIT: true,
	syscall.SYS_IO_GETEVENTS:    true,
	333:                         true, // io_pgetevents
	426:                         true, // io_uring_enter
	syscall.SYS_READ:            true, // these: on a socket with a timeout
	syscall.SYS_READV:           true,
	syscall.SYS_WRITE:           true,
	syscall.SYS_WRITEV:          true,
	syscall.SYS_RECVFROM:        true,
	syscall.SYS_RECVMSG:         true,
	299:                         true, // recvmmsg
	syscall.SYS_SENDTO:          true,
	syscall.SYS_SENDMSG:         true,
	syscall.SYS_ACCEPT:          true,
	syscall.SYS_ACCEPT4:         true,
}

func where(r *syscall.PtraceRegs) (pc, sp, fp uint64) { return r.Rip, r.Rsp, r.Rbp }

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
