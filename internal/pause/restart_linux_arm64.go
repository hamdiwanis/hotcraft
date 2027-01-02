package pause

import (
	"encoding/binary"
	"fmt"
	"io"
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
	resumes  bool // the kernel may go on with it through restart_syscall
	begun    bool // it was sent to make the call again
	entered  bool // and has done so
	waiting  bool // and waits in it
}

// call is a system call: its number, 6 arguments, stack pointer and program
// counter.
type call [9]uint64

func (r *repeat) underway() bool { return r.begun && !r.waiting }
func (r *repeat) inside() bool   { return r.waiting }

// look must come after the thread was attached to and before it is stopped. If a
// signal has stopped it by now, what was seen before still holds. It returns false
// for a thread that runs: it may be about to wait.
func (r *repeat) look(pid, tid int) bool {
	c := waits(pid, tid)
	for n := 0; n < 3 && restartable[c[0]]; n++ {
		was := switches(pid, tid)
		c = waits(pid, tid)
		if switches(pid, tid) == was && restartable[c[0]] { // or that may have been the next call already
			r.call, r.switches = c, was
			break
		}
	}
	return c[8] != 0
}

// arrive notes that the thread waits in its call again. Until then, a signal may be
// on its way that only comes because the thread is traced.
func (r *repeat) arrive(pid, tid int) {
	if r.entered && !r.waiting {
		c := waits(pid, tid)
		r.waiting = c[0] == r.call[0] && c[8] == r.call[8] && state(pid, tid) == "S" // or it has stopped just now
	}
}

func repeatable(th *thread) {
	var r syscall.PtraceRegs
	if syscall.PtraceGetRegs(th.tid, &r) == nil && resumable[r.Regs[8]] {
		var code [4]byte
		syscall.PtracePeekText(th.tid, uintptr(r.Pc), code[:])
		th.resumes = code == [4]byte{1, 0, 0, 0xd4} // it's about to make a system call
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
//
// This is also done with calls that the kernel would go on with through
// restart_syscall, if the thread may be killed for that: few filters allow it.
func (t *tracer) restart(th *thread) bool {
	const eintr = ^uint64(syscall.EINTR) + 1
	var r syscall.PtraceRegs
	if syscall.PtraceGetRegs(th.tid, &r) != nil {
		return false
	}
	c := th.call
	dropped := th.signal != atCall && ignores(t.pid, th.signal)
	if dropped {
		th.signal = 0 // it only came because the thread is traced
	}
	if th.begun && (dropped || th.asked) && r.Pc == c[8]-4 { // asked: a signal had stopped it just before
		ptrace(syscall.PTRACE_SYSCALL, th.tid, 0)
		return true
	}
	if th.begun {
		if th.signal == atCall && th.entered {
			th.signal = 0
			if r.Regs[0] != eintr || c[7] == 0 {
				return false // the call is over
			}
			// If a signal is why, it comes now.
			r.Pc, r.Regs[0] = r.Pc-4, c[1]
			if syscall.PtraceSetRegs(th.tid, &r) != nil {
				return false
			}
			th.entered, th.waiting = false, false // letting go now would hide that signal from the call
			ptrace(syscall.PTRACE_SYSCALL, th.tid, 0)
			return true
		}
		if th.signal == atCall {
			if r.Regs[8] == syscall.SYS_RESTART_SYSCALL {
				r.Regs[8] = c[0]
				syscall.PtraceSetRegs(th.tid, &r)
				setCall(th.tid, int32(c[0]))
			}
			// Detaching here would end the call with EINTR.
			th.signal, th.entered = 0, true
			ptrace(syscall.PTRACE_SYSCALL, th.tid, 0)
			return true
		}
		if r.Pc == c[8]-4 {
			r.Pc, r.Regs[0], r.Regs[8] = c[8], eintr, c[0]
			syscall.PtraceSetRegs(th.tid, &r)
		}
		return false
	}
	x := r.Regs
	if th.resumes && Restricted(t.pid, th.tid) {
		if th.signal != 0 {
			r.Pc, r.Regs[0] = r.Pc+4, eintr
			syscall.PtraceSetRegs(th.tid, &r)
			return false
		}
		th.call, th.begun = call{0: x[8], 8: r.Pc + 4}, true
		ptrace(syscall.PTRACE_SYSCALL, th.tid, 0)
		return true
	}
	if th.signal != 0 || x[0] != eintr || !restartable[c[0]] || c != inCall(&r, c[1]) ||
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

// inCall returns the call that a thread comes from, whose first argument is gone.
func inCall(r *syscall.PtraceRegs, first uint64) call {
	return call{r.Regs[8], first, r.Regs[1], r.Regs[2], r.Regs[3], r.Regs[4], r.Regs[5], r.Sp, r.Pc}
}

// ignores reports whether a signal does nothing in the program.
func ignores(pid, signal int) bool {
	if signal <= 0 || signal > 64 {
		return false
	}
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	has := func(name string) bool {
		_, s, _ := strings.Cut(string(b), "\n"+name+":")
		var mask uint64
		fmt.Sscanf(s, "%x", &mask)
		return mask>>(signal-1)&1 != 0
	}
	switch syscall.Signal(signal) {
	case syscall.SIGCHLD, syscall.SIGCONT, syscall.SIGURG, syscall.SIGWINCH:
		return has("SigIgn") || len(b) > 0 && !has("SigCgt")
	}
	return has("SigIgn")
}

// setCall changes which system call a thread makes that is about to.
func setCall(tid int, nr int32) {
	const setRegisters, systemCall = 0x4205, 0x404
	v := syscall.Iovec{Base: (*byte)(unsafe.Pointer(&nr)), Len: 4}
	syscall.Syscall6(syscall.SYS_PTRACE, setRegisters, uintptr(tid), systemCall, uintptr(unsafe.Pointer(&v)), 0, 0)
}

// resumable are the calls that restart_syscall can go on with.
var resumable = map[uint64]bool{
	syscall.SYS_FUTEX:           true,
	syscall.SYS_NANOSLEEP:       true,
	syscall.SYS_CLOCK_NANOSLEEP: true,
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
// close is not among them. Connect waits for the same connection again.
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
	269:                         true, // sendmmsg
	286:                         true, // preadv2
	287:                         true, // pwritev2
	syscall.SYS_SPLICE:          true,
	syscall.SYS_SENDFILE:        true,
	syscall.SYS_CONNECT:         true,
	syscall.SYS_ACCEPT:          true,
	syscall.SYS_ACCEPT4:         true,
}

// DWARF's numbers of registers. The program counter has none.
const frameReg, stackReg, pcReg = 29, 31, 255

const registerCount = 33 // with the program counter

func registers(r *syscall.PtraceRegs) frame {
	f := frame{pc: r.Pc, inner: true}
	copy(f.reg[:], r.Regs[:])
	f.reg[stackReg] = r.Sp
	return f
}

// beforeSignal returns where the thread was when a signal came, if f is in the
// kernel's code that comes after the handler. That has no unwind table here.
func beforeSignal(f *frame, mem io.ReaderAt) (up frame, ok bool) {
	const info, context = 128, 184 // siginfo_t, and where ucontext_t has the registers
	var code [8]byte
	if _, err := mem.ReadAt(code[:], int64(f.pc)); err != nil || code != [8]byte{0x68, 0x11, 0x80, 0xd2, 1, 0, 0, 0xd4} {
		return up, false
	}
	b := make([]byte, 33*8)
	if _, err := mem.ReadAt(b, int64(f.reg[stackReg]+info+context)); err != nil {
		return up, false
	}
	for i := range 32 {
		up.reg[i] = binary.LittleEndian.Uint64(b[8*i:])
	}
	up.pc, up.inner, up.back = binary.LittleEndian.Uint64(b[32*8:])&addressBits, true, savedAt
	return up, true
}

// interrupted is only for x86-64: here a jump is one instruction, so no thread
// comes back into the middle of one.
func interrupted(b []byte, i int, text []span) (sp, start, end uint64, ok bool) {
	return 0, 0, 0, false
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

// own returns where a thread keeps its own data. glibc and musl put it at the
// top of the thread's stack.
func own(tid int, _ *syscall.PtraceRegs) (at uint64) {
	const registers, threadPointer = 0x4204, 0x401
	v := syscall.Iovec{Base: (*byte)(unsafe.Pointer(&at)), Len: 8}
	syscall.Syscall6(syscall.SYS_PTRACE, registers, uintptr(tid), threadPointer, uintptr(unsafe.Pointer(&v)), 0, 0)
	return at
}
