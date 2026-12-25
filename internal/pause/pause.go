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

// A Pauser stops the threads of one process.
type Pauser interface {
	// Do stops every thread, runs f and lets them go on. It starts over if a
	// thread stopped where busy says it must not be. It returns how long the
	// process stood still.
	Do(busy func(pc uint64) bool, f func() error) (time.Duration, error)
	// Stacks returns where the threads are: program counters and return
	// addresses in the program itself or in the memory that holds pool.
	Stacks(pool uint64) ([]uint64, error)
	// Active returns which piece of code a thread may be in, or return to:
	// -1 is none, and len(code) means that it can't tell. Do must be running it. The functions in frames, which are sorted,
	// keep frame pointers. The thread held waits below the frame at stack, in
	// code that doesn't matter; for it, the second result is true.
	Active(code, frames [][2]uint64, pool uint64, held int, stack uint64) (int, bool)
	// Learn tells where the unwind records of code are that was loaded later.
	Learn([]Frame)
	// Outside is for f: it fails if a thread is in one of these pieces of code,
	// or returns to it. Do tries again then, for up to a second after since.
	Outside(code []Code, since time.Time) error
	Close()
}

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
