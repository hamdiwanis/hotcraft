package pause

import (
	"bytes"
	"encoding/binary"
	"slices"
	"syscall"
)

const (
	ntFP        = 2
	ntSVE       = 0x405
	ntStreaming = 0x40b
	ntGCS       = 0x410

	// What the kernel has in front of SVE's registers: its size, two lengths of a
	// vector, and whether the registers are there.
	sveHead = 16
	fpSize  = 528
	mostSVE = 3 << 10 // the kernel has 4096 bytes for all of it
)

var systemCall = []byte{1, 0, 0, 0xd4}

// look fails for a thread that can't be put back.
func (s *Stopped) look() bool {
	r := &s.Regs
	if s.at(r.Pc) || int64(r.Regs[0]) == -int64(syscall.EINTR) && s.at(r.Pc-4) {
		s.Waits, s.Call, s.Arg = true, r.Regs[8], r.Regs[1]
		return true
	}
	b, err := getSet(s.TID, ntStreaming, sveHead)
	return err != nil || !wide(b) // it uses the registers of SME
}

func (s *Stopped) at(pc uint64) bool {
	var code [4]byte
	_, err := syscall.PtracePeekText(s.TID, uintptr(pc), code[:])
	return err == nil && bytes.Equal(code[:], systemCall)
}

func wide(b []byte) bool {
	return len(b) >= sveHead && binary.LittleEndian.Uint16(b[12:])&1 != 0
}

// vectors returns the vector registers, with those of SVE if the thread uses them.
func vectors(tid int) ([]byte, error) {
	b, err := getSet(tid, ntSVE, stateRoom)
	if err != nil || !wide(b) {
		return getSet(tid, ntFP, fpSize)
	}
	if _, all := sve(b); all > mostSVE {
		return nil, syscall.EMSGSIZE
	}
	return b, nil
}

// Shadowed reports whether a stopped thread keeps its return addresses a second time
// (Guarded Control Stack). Then it can't go back the way it does here.
func Shadowed(tid int) bool {
	b, err := getSet(tid, ntGCS, 24)
	return err == nil && binary.LittleEndian.Uint64(b) != 0
}

// way is what the thread needs to go back without hotcraft: what the kernel puts
// on the stack for a signal handler. Only the return from one sets all registers.
type way struct {
	_       [144]byte
	_       uint64
	OnStack uint64
	_       uint64
	Mask    uint64
	_       [136]byte
	Regs    [31]uint64
	SP      uint64
	PC      uint64
	State   uint64
	_       uint64
	FP      struct {
		Kind, Size, Status, Mode uint32
		V                        [32][16]byte
	}
}

// sve is how long SVE's registers are in the state of a thread: 32 vectors, and 16
// predicates and another one with a bit for each byte.
func sve(b []byte) (vector, all int) {
	if len(b) == fpSize {
		return 0, 0
	}
	vector = int(binary.LittleEndian.Uint16(b[8:]))
	return vector, 32*vector + 17*vector/8
}

func (b *Borrowed) wayAt() uint64 {
	size := binary.Size(way{}) + 16
	if _, all := sve(b.state); all > 0 {
		size += sveHead + all
	}
	return (b.regs.Sp - uint64(size)) &^ 15
}

func (b *Borrowed) wayBack(uint64) error {
	const unknown = 1 << 16 // the kernel leaves the signal stack as it is then
	le := binary.LittleEndian
	r := b.regs
	if c := b.th.call; int64(r.Regs[0]) == -int64(syscall.EINTR) && restartable[c[0]] && c == inCall(&r, c[1]) {
		r.Pc, r.Regs[0] = r.Pc-4, c[1]
	}
	w := way{OnStack: unknown, Mask: b.mask, Regs: r.Regs, SP: r.Sp, PC: r.Pc, State: r.Pstate}
	w.FP.Kind, w.FP.Size = 0x46508001, fpSize
	vector, all := sve(b.state)
	for i := range w.FP.V {
		if all > 0 {
			copy(w.FP.V[i][:], b.state[sveHead+i*vector:])
		} else {
			copy(w.FP.V[i][:], b.state[i*16:])
		}
	}
	status := b.state[len(b.state)-16:]
	if all > 0 {
		status = b.state[(sveHead+all+15)&^15:]
	}
	w.FP.Status, w.FP.Mode = le.Uint32(status), le.Uint32(status[4:])
	var out bytes.Buffer
	binary.Write(&out, le, w)
	if all > 0 {
		size := (sveHead + all + 15) &^ 15
		binary.Write(&out, le, []uint32{0x53564501, uint32(size), uint32(vector), 0})
		out.Write(b.state[sveHead:size])
	}
	out.Write(make([]byte, 16))
	return b.Write(b.wayAt(), out.Bytes())
}

func (b *Borrowed) prepare(r *syscall.PtraceRegs, nr uint64, args []uint64) {
	r.Pc, r.Regs[8], r.Regs[21] = b.gate, nr, b.wayAt()
	copy(r.Regs[:], args)
}

func (b *Borrowed) prepareCall(r *syscall.PtraceRegs, fn uint64, args []uint64) {
	r.Pc, r.Regs[19], r.Regs[21], r.Regs[29] = b.Region[0], fn, b.wayAt(), 0
	r.Sp = b.Region[0] + b.Region[1] - 64
	copy(r.Regs[:], args)
}

func result(r *syscall.PtraceRegs) uint64   { return r.Regs[0] }
func returned(r *syscall.PtraceRegs) uint64 { return r.Regs[20] }

// goHome puts the thread where it was. It goes on with a system call that has a time
// limit through restart_syscall, as the kernel would have done: otherwise the time
// starts anew. The rest is up to restart.
func (b *Borrowed) goHome() {
	kind := ntFP
	if len(b.state) != fpSize {
		kind = ntSVE
	}
	setSet(b.th.tid, kind, b.state)
	r := b.regs
	if s := (Stopped{TID: b.th.tid}); s.at(r.Pc) && timed(&r) {
		r.Regs[8] = syscall.SYS_RESTART_SYSCALL
	}
	syscall.PtraceSetRegs(b.th.tid, &r)
	b.th.switches = switches(b.t.pid, b.th.tid) - 1
}

// timed reports whether a call waits for a time that began with it.
func timed(r *syscall.PtraceRegs) bool {
	const absolute = 1
	switch r.Regs[8] {
	case syscall.SYS_NANOSLEEP:
		return true
	case syscall.SYS_CLOCK_NANOSLEEP:
		return r.Regs[1]&absolute == 0
	case syscall.SYS_FUTEX:
		return slices.Contains([]uint64{0, 128}, r.Regs[1]) && r.Regs[3] != 0 // FUTEX_WAIT
	}
	return false
}
