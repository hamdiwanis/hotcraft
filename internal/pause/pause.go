// Package pause stops the threads of another process from outside, without
// that process noticing.
package pause

import (
	"errors"
	"time"
)

// ErrUnavailable means this process may not stop the other one's threads.
// Nothing was changed, and another way can be tried.
var ErrUnavailable = errors.New("ptrace is not available")

// ErrGone means that nothing in the process listens to hotcraft anymore.
var ErrGone = errors.New("the program closed its connection to hotcraft, or replaced itself with exec, and can't be patched anymore; restart it")

// ErrHeld means that a program was killed while a debugger had it stopped.
var ErrHeld = errors.New("the program was killed, but a debugger still holds what is left of it")

// A Pauser stops the threads of one process.
type Pauser interface {
	// Do stops every thread, runs f and lets them go on. It starts over if a
	// thread is where busy, unless it is nil, says it must not be, or comes back
	// there: a signal handler or a call may have it elsewhere now. It returns how
	// long the process stood still.
	Do(busy Busy, f func() error) (time.Duration, error)
	// Stacks returns where the threads are, in the program itself or in one of
	// the given ranges.
	Stacks(own [][2]uint64) ([]Stack, error)
	// Active returns which piece of code a thread may be in, or return to:
	// -1 is none, and len(code) means that it can't tell. Do must be running it.
	// The functions in frames, which are sorted, keep frame pointers. The thread
	// held waits below the frame at stack, in code that doesn't matter; for it,
	// the second result is true. What called main is above it, and nothing else.
	Active(code, frames, own, main [][2]uint64, held int, stack uint64) (int, bool)
	// Learn tells where the unwind records of code are that was loaded later.
	Learn([]Frame)
	// Outside is for f: it fails if a thread is in one of these pieces of code,
	// or returns to it. Do tries again then, for up to a second after since.
	Outside(code []Code, since time.Time) error
	// Threads copies the registers and stacks of all threads.
	Threads() ([]Thread, error)
	Close()
}

// Busy says whether a thread must not be at pc. at is where on the stack that
// address was found, or 0 if the thread is there now.
type Busy func(pc, at uint64) bool

// Frame is the unwind record of a piece of code.
type Frame struct{ From, To, Record uint64 }

// Code is a function's code, or a part of it.
type Code struct {
	From, To uint64
	Name     string
}

// InUse means that a thread runs a function it should have left.
type InUse struct{ Code }

func (e *InUse) Error() string { return e.Name + " is still running" }

// Stack is where a thread is: its program counter and its return addresses,
// the latest call first.
type Stack struct {
	Thread uint64
	Ran    uint64 // changes when it has used CPU time outside the system, on macOS; or 0
	At     []uint64
	SP     []uint64 // the stack pointer in each of these calls; on macOS that of the last one
	Low    uint64   // where the stack's memory begins, if that's known (macOS)
	Own    uint64   // where the thread keeps its own data, or 0
	PID    int      // of its process (Linux)
	Cut    bool     // some may be missing
	Maybe  []uint64 // then: further ones, which may be left over from earlier calls
	Lost   bool     // then: Maybe doesn't have the rest either
	Silent bool     // then: because its process doesn't answer
	Fork   bool     // it's in a process that the program has forked
}
