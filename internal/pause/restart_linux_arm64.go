package pause

import (
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

func native(r *syscall.PtraceRegs) bool { return true }

// repeat is what it takes to repeat a system call here.
type repeat struct {
	sp, pc uint64 // where the thread waited in a call before it was stopped, or 0
	begun  bool   // it was sent to make the call again
}

func (r *repeat) underway() bool { return r.begun }

// look must come after the thread was attached to and before it is stopped.
func (r *repeat) look(pid, tid int) { _, r.sp, r.pc, _ = waits(pid, tid) }

// restart makes a thread repeat the system call that stopping it
// interrupted. The kernel does so on its own for most calls, such as poll
// and nanosleep, with the time that was left. A few return EINTR instead
// (see signal(7)); a timeout given to one of those starts anew.
//
// Unlike on x86, the kernel has decided by the time the thread stops. So the
// thread is sent back to the instruction that makes the call, and let go when
// it gets there. If a signal arrives before, the call did end with EINTR, as
// the program expects.
//
// The same registers also mean that a signal ended the call and its handler
// has just returned. Then the call must not be repeated. But no handler can
// start unnoticed in a thread that is attached to, so this can't be so if the
// thread was seen waiting in the call since then.
func (t *tracer) restart(th *thread) bool {
	const eintr = ^uint64(syscall.EINTR) + 1
	var r syscall.PtraceRegs
	if syscall.PtraceGetRegs(th.tid, &r) != nil {
		return false
	}
	if th.begun {
		if th.signal == atCall {
			th.signal = 0
		} else if r.Pc == th.pc-4 {
			r.Pc, r.Regs[0] = th.pc, eintr
			syscall.PtraceSetRegs(th.tid, &r)
		}
		return false
	}
	if th.signal != 0 || r.Regs[0] != eintr || !restartable[r.Regs[8]] || r.Pc != th.pc || r.Sp != th.sp {
		return false
	}
	arg, ok := argument(t.pid, th.tid, r.Regs[8])
	if !ok {
		return false
	}
	r.Pc, r.Regs[0] = th.pc-4, arg
	if syscall.PtraceSetRegs(th.tid, &r) != nil {
		return false
	}
	th.begun = true
	ptrace(syscall.PTRACE_SYSCALL, th.tid, 0)
	return true
}

// waits returns the first argument, stack pointer and program counter of the
// system call a thread waits in.
func waits(pid, tid int) (arg, sp, pc uint64, ok bool) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/syscall", pid, tid))
	f := strings.Fields(string(b)) // number, 6 arguments, sp, pc
	if len(f) != 9 {
		return 0, 0, 0, false
	}
	arg, _ = strconv.ParseUint(f[1], 0, 64)
	sp, _ = strconv.ParseUint(f[7], 0, 64)
	pc, _ = strconv.ParseUint(f[8], 0, 64)
	return arg, sp, pc, true
}

// argument returns the first argument of the call that a stopped thread was
// in. Its register holds the result by now. The kernel still knows it, but
// shows it only for a thread with a call number, and that is gone too.
func argument(pid, tid int, number uint64) (uint64, bool) {
	const ntSystemCall = 0x404
	set := func(n int32) bool {
		v := syscall.Iovec{Base: (*byte)(unsafe.Pointer(&n)), Len: 4}
		_, _, e := syscall.RawSyscall6(syscall.SYS_PTRACE, syscall.PTRACE_SETREGSET, uintptr(tid), ntSystemCall, uintptr(unsafe.Pointer(&v)), 0, 0)
		return e == 0
	}
	if !set(int32(number)) {
		return 0, false
	}
	arg, _, _, ok := waits(pid, tid)
	return arg, set(-1) && ok
}

// restartable are the calls that did nothing yet when they return EINTR.
// close and connect are not among them.
var restartable = map[uint64]bool{
	syscall.SYS_EPOLL_PWAIT:     true,
	441:                         true, // epoll_pwait2
	syscall.SYS_SEMOP:           true,
	syscall.SYS_SEMTIMEDOP:      true,
	syscall.SYS_RT_SIGTIMEDWAIT: true,
	syscall.SYS_IO_GETEVENTS:    true,
	292:                         true, // io_pgetevents
	426:                         true, // io_uring_enter
	syscall.SYS_READ:            true, // these: on a socket with a timeout
	syscall.SYS_READV:           true,
	syscall.SYS_WRITE:           true,
	syscall.SYS_WRITEV:          true,
	syscall.SYS_RECVFROM:        true,
	syscall.SYS_RECVMSG:         true,
	syscall.SYS_RECVMMSG:        true,
	syscall.SYS_SENDTO:          true,
	syscall.SYS_SENDMSG:         true,
	syscall.SYS_ACCEPT:          true,
	syscall.SYS_ACCEPT4:         true,
}

// where includes the 16 bytes below the stack pointer, where Go keeps the
// frame record of the current function.
func where(r *syscall.PtraceRegs) (pc, sp, fp, link uint64) {
	return r.Pc, r.Sp - 16, r.Regs[29], unsigned(r.Regs[30])
}

// unsigned removes the signature that newer CPUs add to a return address.
func unsigned(v uint64) uint64 { return v & (1<<48 - 1) }

// isCall reports whether the 8 bytes before an address end in a call.
func isCall(b []byte) bool {
	in := binary.LittleEndian.Uint32(b[4:])
	return in>>26 == 0x25 || in&0xfffffc1f == 0xd63f0000 // bl, blr
}
