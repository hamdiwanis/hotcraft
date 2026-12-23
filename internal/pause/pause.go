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
	Close()
}
