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
	call     call // the one the thread waited in before it was stopped
	switches int  // how often it had gone to sleep by then
	begun    bool // it was sent to make the call again
	entered  bool // and has done so
}

// call is a system call: its number, 6 arguments, stack pointer and program
// counter.
type call [9]uint64

func (r *repeat) underway() bool { return r.begun && !r.entered }
func (r *repeat) inside() bool   { return r.entered }

// look must come after the thread was attached to and before it is stopped.
func (r *repeat) look(pid, tid int) {
	for n := 0; n < 3 && restartable[waits(pid, tid)[0]]; n++ {
		r.switches = switches(pid, tid)
		r.call = waits(pid, tid)
		if switches(pid, tid) == r.switches {
			return
		}
		r.call = call{} // that may have been the next call already
	}
}

// restart makes a thread repeat the system call that stopping it
// interrupted. The kernel does so on its own for most calls, such as poll
// and nanosleep, with the time that was left. A few return EINTR instead
// (see signal(7)); a timeout given to one of those starts anew.
//
// Unlike on x86, the kernel has decided by the time the thread stops. So the
// thread is sent back to the instruction that makes the call, and let go when
// it waits again. If a signal arrives before, the call did end with EINTR, as
// the program expects.
//
// The first argument is only known from before the stop: the result has taken
// its register. So the thread must have slept in that same call until it was
// stopped. That also rules out that a signal ended the call and its handler
// has just returned.
func (t *tracer) restart(th *thread) bool {
	const eintr = ^uint64(syscall.EINTR) + 1
	var r syscall.PtraceRegs
	if syscall.PtraceGetRegs(th.tid, &r) != nil {
		return false
	}
	c := th.call
	if th.begun {
		if th.signal == atCall {
			// Detaching here would end the call with EINTR.
			th.signal, th.entered = 0, true
			ptrace(syscall.PTRACE_CONT, th.tid, 0)
			return true
		}
		if r.Pc == c[8]-4 {
			r.Pc, r.Regs[0] = c[8], eintr
			syscall.PtraceSetRegs(th.tid, &r)
		}
		return false
	}
	x := r.Regs
	if th.signal != 0 || x[0] != eintr || !restartable[c[0]] || c != (call{x[8], c[1], x[1], x[2], x[3], x[4], x[5], r.Sp, r.Pc}) ||
		switches(t.pid, th.tid) != th.switches+1 {
		return false
	}
	r.Pc, r.Regs[0] = r.Pc-4, c[1]
	if syscall.PtraceSetRegs(th.tid, &r) != nil {
		return false
	}
	th.begun = true
	ptrace(syscall.PTRACE_SYSCALL, th.tid, 0)
	return true
}

// waits returns the system call a thread waits in, or zeros.
func waits(pid, tid int) (c call) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/syscall", pid, tid))
	f := strings.Fields(string(b))
	if len(f) != len(c) {
		return c
	}
	for i := range c {
		c[i], _ = strconv.ParseUint(f[i], 0, 64)
	}
	return c
}

// switches returns how often a thread has gone to sleep.
func switches(pid, tid int) (n int) {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/status", pid, tid))
	_, s, _ := strings.Cut(string(b), "\nvoluntary_ctxt_switches:")
	fmt.Sscan(s, &n)
	return n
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

// DWARF's numbers of registers. The program counter has none.
const frameReg, stackReg, pcReg = 29, 31, 255

const registerCount = 33 // with the program counter

const addressBits = 1<<48 - 1 // the rest may be a signature

func registers(r *syscall.PtraceRegs) frame {
	f := frame{pc: r.Pc, inner: true}
	copy(f.reg[:], r.Regs[:])
	f.reg[stackReg] = r.Sp
	return f
}

// link is where a function returns to that has no frame, because it calls
// nothing.
func (f *frame) link() uint64 {
	if f.inner {
		return f.reg[30] & addressBits
	}
	return 0
}

// below the stack pointer, Go keeps the frame record of the current function.
const below = 16

// isCall reports whether the 8 bytes before an address end in a call.
func isCall(b []byte) bool {
	in := binary.LittleEndian.Uint32(b[4:])
	return in>>26 == 0x25 || in&0xfffffc1f == 0xd63f0000 // bl, blr
}

// own returns where a thread keeps its own data. glibc and musl put it at the
// top of the thread's stack.
func own(tid int, _ *syscall.PtraceRegs) (at uint64) {
	const registers, threadPointer = 0x4204, 0x401
	v := syscall.Iovec{Base: (*byte)(unsafe.Pointer(&at)), Len: 8}
	syscall.Syscall6(syscall.SYS_PTRACE, registers, uintptr(tid), threadPointer, uintptr(unsafe.Pointer(&v)), 0, 0)
	return at
}
