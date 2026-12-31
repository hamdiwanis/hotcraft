package agent

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"slices"
	"syscall"
)

// Where some registers are among all, and among those that a function keeps
// for its caller.
var (
	numRegs, numSaved = 34, 19 // arm64: x0 to x30, sp, pc, flags; x19 to x29, d8 to d15
	SP, PC            = 31, 32
	FP                = 29
)

func init() {
	if runtime.GOARCH == "amd64" { // r8 to r15, rdi, rsi, rbp, rbx, rdx, rax, rcx, rsp, rip, flags
		numRegs, numSaved = 18, 6 // rbx, rbp, r12 to r15
		SP, PC, FP = 15, 16, 10
	}
}

// Crash is a thread of the program that crashed and waits.
type Crash struct {
	slot   uint64
	Signal syscall.Signal
	Code   int // why the signal was sent, as in siginfo_t
	Addr   uint64
	Regs   []uint64
	Depth  int      // how many calls it was in
	Frames []Frame  // the innermost and the outermost of them
	Inner  int      // how many of Frames are the innermost
	Middle []uint64 // different places in the calls between, or nil if there were too many
	Caught uint64   // the C++ exception that it caught last, or 0
	Thrown int      // how many it hasn't caught yet, or -1 if nobody knows

	applied uint64 // how often code had been replaced then
}

// Frame is a call that hasn't returned.
type Frame struct {
	PC, SP uint64
	Exact  bool     // PC is where it crashed, and not a return address
	Saved  []uint64 // the registers a function keeps for its caller, as they are in this call
	Name   string   // of a library's function, "?" if it's hidden, or "" if this isn't code
}

const (
	halfFrames = 128
	maxMiddle  = 64
	nameLen    = 56
)

func (a *Conn) addCrash(b []byte) error {
	head := 8 * (9 + numRegs + maxMiddle)
	size := 8*(3+numSaved) + nameLen
	if len(b) < head || (len(b)-head)%size != 0 {
		return ErrDamaged
	}
	frames := uint64(len(b)-head) / uint64(size)
	words := func(n int) []uint64 {
		out := make([]uint64, n)
		for i := range out {
			out[i] = le.Uint64(b[i*8:])
		}
		b = b[n*8:]
		return out
	}
	h := words(9)
	if frames != min(h[4], 2*halfFrames) {
		return ErrDamaged
	}
	c := &Crash{slot: h[0], Signal: syscall.Signal(h[1]), Code: int(int64(h[2])), Addr: h[3], Depth: int(h[4]), applied: h[6], Caught: h[7], Thrown: int(int64(h[8]))}
	c.Regs = words(numRegs)
	middle := words(maxMiddle)
	if h[5] <= maxMiddle {
		c.Middle = append([]uint64{}, middle[:h[5]]...)
	}
	for len(b) > 0 {
		f := Frame{}
		w := words(3 + numSaved)
		f.PC, f.SP, f.Exact, f.Saved = w[0], w[1], w[2] != 0, w[3:]
		name, _, _ := bytes.Cut(b[:nameLen], []byte{0})
		f.Name = string(name)
		b = b[nameLen:]
		c.Frames = append(c.Frames, f)
	}
	c.Inner = len(c.Frames)
	if c.Depth > 2*halfFrames { // the outer half is a ring
		c.Inner = halfFrames
		first := (c.Depth - halfFrames) % halfFrames
		ring := c.Frames[halfFrames:]
		c.Frames = append(append(c.Frames[:halfFrames:halfFrames], ring[first:]...), ring[:first]...)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.crashes) >= 1<<13 { // no program has so many threads that crash
		return ErrDamaged
	}
	a.crashes = append(a.crashes, c)
	return nil
}

// Crashed returns a thread that crashed since the last call, or nil. It
// doesn't wait.
func (a *Conn) Crashed() *Crash {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.crashes) == 0 {
		return nil
	}
	c := a.crashes[0]
	a.crashes = a.crashes[1:]
	return c
}

// CrashedBefore returns the threads that crashed before code was replaced the
// last time and that Crashed hasn't returned.
func (a *Conn) CrashedBefore() ([]*Crash, error) {
	v, err := a.ask(opSettle, le.AppendUint64(nil, 1), 2)
	if err != nil {
		return nil, err
	}
	now := v[0]
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []*Crash
	a.crashes = slices.DeleteFunc(a.crashes, func(c *Crash) bool {
		if c.applied < now {
			out = append(out, c)
		}
		return c.applied < now
	})
	return out, nil
}

// anyCrashed reports whether some thread has crashed and waits. It works while
// all are stopped.
func (a *Conn) anyCrashed() (bool, error) {
	v, err := a.ask(opSettle, le.AppendUint64(nil, 0), 2)
	return err == nil && v[1] > 0, err
}

// CrashedAt reports whether an address is in what the kernel wrote about a crash:
// the thread doesn't go on where it says. It works while all are stopped.
func (a *Conn) CrashedAt(at uint64) bool {
	yes, err := a.number(opCrashed, le.AppendUint64(nil, at))
	return err == nil && yes != 0
}

// Resume lets the thread go on with these registers and the first 16 vector
// registers, after it has ended some catches.
func (a *Conn) Resume(c *Crash, regs []uint64, vec [32]uint64, catches int) error {
	body := le.AppendUint64(nil, c.slot)
	body, _ = binary.Append(body, le, regs)
	body, _ = binary.Append(body, le, vec[:])
	body = le.AppendUint64(body, uint64(catches))
	_, err := a.request(opResume, body)
	return err
}

// Drop lets the thread die of its signal, and the program with it.
func (a *Conn) Drop(c *Crash) error {
	_, err := a.request(opResume, le.AppendUint64(nil, c.slot))
	return err
}
