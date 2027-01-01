package pause

import (
	"bytes"
	"encoding/binary"
	"syscall"
	"unsafe"
)

var systemCall = []byte{0x0f, 0x05}

const ntXState = 0x202

func vectors(tid int) ([]byte, error) { return getSet(tid, ntXState, stateRoom) }

func (s *Stopped) look() bool {
	switch r := &s.Regs; -int64(r.Rax) {
	case int64(syscall.EINTR), 512, 513, 514, 516:
		s.Waits, s.Call, s.Arg = int64(r.Orig_rax) >= 0, r.Orig_rax, r.Rsi
	}
	return true
}

// way is what the thread needs to go back without hotcraft. It is on its stack,
// below the 128 bytes that a function may use without saying so.
type way struct {
	regs       syscall.PtraceRegs
	mask       uint64
	state      uint64 // address of the FPU's state, or 0 if it didn't change
	flags, rip uint64
}

func (b *Borrowed) wayAt() uint64 { return b.regs.Rsp - 128 - uint64(unsafe.Sizeof(way{})) }

func (b *Borrowed) wayBack(state uint64) error {
	r := b.regs
	if int64(r.Orig_rax) >= 0 {
		switch again(&r); -int64(r.Rax) {
		case 512, 513, 514: // ERESTARTSYS, ERESTARTNOINTR, ERESTARTNOHAND
			r.Rax = r.Orig_rax
			r.Rip -= 2
		case 516: // ERESTART_RESTARTBLOCK
			r.Rax = syscall.SYS_RESTART_SYSCALL
			r.Rip -= 2
		}
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, way{r, b.mask, state, r.Eflags, r.Rip})
	return b.Write(b.wayAt(), out.Bytes())
}

func (b *Borrowed) prepare(r *syscall.PtraceRegs, nr uint64, args []uint64) {
	r.Rip, r.Rax, r.Orig_rax, r.R13 = b.gate, nr, ^uint64(0), b.wayAt()
	for i, p := range []*uint64{&r.Rdi, &r.Rsi, &r.Rdx, &r.R10, &r.R8, &r.R9}[:len(args)] {
		*p = args[i]
	}
}

func (b *Borrowed) prepareCall(r *syscall.PtraceRegs, fn uint64, args []uint64) {
	r.Rip, r.Rbx, r.R13, r.Orig_rax = b.Region[0], fn, b.wayAt(), ^uint64(0)
	r.Rsp = b.Region[0] + b.Region[1] - 64
	r.Eflags &^= 1<<10 | 1<<8 // direction, single step
	for i, p := range []*uint64{&r.Rdi, &r.Rsi, &r.Rdx, &r.Rcx, &r.R8, &r.R9}[:len(args)] {
		*p = args[i]
	}
}

func result(r *syscall.PtraceRegs) uint64   { return r.Rax }
func returned(r *syscall.PtraceRegs) uint64 { return r.R12 }

func (b *Borrowed) goHome() {
	setSet(b.th.tid, ntXState, b.state)
	syscall.PtraceSetRegs(b.th.tid, &b.regs)
}
