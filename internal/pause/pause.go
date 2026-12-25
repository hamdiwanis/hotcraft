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
	// Stacks returns where the threads are in the program itself or in the
	// memory that holds pool.
	Stacks(pool uint64) ([]Stack, error)
	// Active returns which piece of code a thread may be in, or return to:
	// -1 is none, and len(code) means that it can't tell. Do must be running it. The functions in frames, which are sorted,
	// keep frame pointers. The thread held waits below the frame at stack, in
	// code that doesn't matter; for it, the second result is true.
	Active(code, frames [][2]uint64, pool uint64, held int, stack uint64) (int, bool)
	// Elsewhere returns which of these addresses aren't in a thread's stack.
	Elsewhere(at []uint64) ([]uint64, error)
	// Deep returns a Pauser whose Do also starts over if a thread is in a
	// signal handler that interrupted it where busy says.
	Deep() Pauser
	Close()
}

// Stack is where a thread is: its program counter and its return addresses,
// the latest call first.
type Stack struct {
	Thread uint64
	Ran    uint64 // the CPU time it has used, on macOS
	At     []uint64
	Cut    bool     // some may be missing
	Maybe  []uint64 // then: further ones, which may be left over from earlier calls
}
