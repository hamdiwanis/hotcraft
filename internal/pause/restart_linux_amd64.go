package pause

import (
	"io"
	"syscall"
)

// native reports whether these are the registers of an x86-64 thread. Under
// an emulator such as Rosetta they are another CPU's, in the wrong places.
func native(r *syscall.PtraceRegs) bool { return r.Cs == 0x33 }

// repeat is what it takes to repeat a system call here. More is needed on arm64.
type repeat struct {
	resumes bool // the kernel would go on with the call through restart_syscall
}

func (repeat) look(pid, tid int) bool { return true }
func (repeat) arrive(pid, tid int)    {}
func (repeat) underway() bool         { return false }
func (repeat) inside() bool           { return false }

// repeatable makes a stopped thread repeat the system call that stopping it
// interrupted. The kernel does so on its own for most calls, such as poll
// and nanosleep, with the time that was left. A few return EINTR instead
// (see signal(7)); a timeout given to one of those starts anew.
//
// ERESTARTNOHAND is what the kernel uses inside for a call that must return
// EINTR if a signal handler runs and be repeated otherwise. A stopped thread
// hasn't made that choice yet. Leaving it to the kernel means that a signal
// arriving at any moment still ends the call, as the program expects. And it
// repeats the call if hotcraft is killed while the thread stands still.
func repeatable(th *thread) {
	var r syscall.PtraceRegs
	if syscall.PtraceGetRegs(th.tid, &r) != nil {
		return
	}
	th.resumes = int64(r.Rax) == -restartBlock && int64(r.Orig_rax) >= 0
	if again(&r) {
		syscall.PtraceSetRegs(th.tid, &r)
	}
}

// What the kernel uses inside for calls that a signal interrupted.
const (
	restartNoHand = 514 // repeat it, unless a handler runs
	restartBlock  = 516 // go on with it through restart_syscall, unless a handler runs
)

// restart keeps a thread from restart_syscall if it may be killed for that: few
// filters allow it. The call is repeated with its whole timeout instead.
func (t *tracer) restart(th *thread) bool {
	var r syscall.PtraceRegs
	if th.resumes && Restricted(t.pid, th.tid) && syscall.PtraceGetRegs(th.tid, &r) == nil {
		r.Rax = ^uint64(restartNoHand - 1)
		syscall.PtraceSetRegs(th.tid, &r)
	}
	return false
}

// again changes the registers so that the call is repeated, if it can be.
func again(r *syscall.PtraceRegs) bool {
	if int64(r.Rax) != -int64(syscall.EINTR) || int64(r.Orig_rax) < 0 || !restartable[r.Orig_rax] {
		return false
	}
	r.Rax = ^uint64(restartNoHand - 1)
	return true
}

// restartable are the calls that did nothing yet when they return EINTR.
// close is not among them. Connect waits for the same connection again.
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
	307:                         true, // sendmmsg
	327:                         true, // preadv2
	328:                         true, // pwritev2
	syscall.SYS_SPLICE:          true,
	syscall.SYS_SENDFILE:        true,
	syscall.SYS_CONNECT:         true,
	syscall.SYS_ACCEPT:          true,
	syscall.SYS_ACCEPT4:         true,
}

// DWARF's numbers of registers.
const frameReg, stackReg, pcReg = 6, 7, 16

// beforeSignal is for arm64: here the C library has the code that comes after a
// signal handler, with an unwind table.
func beforeSignal(f *frame, mem io.ReaderAt) (up frame, ok bool) { return up, false }

const registerCount = 17 // with the program counter

const below = 0

func registers(r *syscall.PtraceRegs) frame {
	return frame{pc: r.Rip, inner: true, reg: [33]uint64{r.Rax, r.Rdx, r.Rcx, r.Rbx, r.Rsi, r.Rdi, r.Rbp, r.Rsp,
		r.R8, r.R9, r.R10, r.R11, r.R12, r.R13, r.R14, r.R15, r.Rip}}
}

func (f *frame) link() uint64 { return 0 }

// own returns where a thread keeps its own data. glibc and musl put it at the
// top of the thread's stack.
func own(_ int, r *syscall.PtraceRegs) uint64 { return r.Fs_base }
