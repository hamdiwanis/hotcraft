//go:build !linux

package pause

import (
	"errors"
	"os/exec"
)

// New returns nil: on this system the agent stops threads itself.
func New(pid, except int) Pauser { return nil }

// Wait waits for a program to end.
func Wait(cmd *exec.Cmd) error { return cmd.Wait() }

// Ran returns 0: the agent says it with the stacks.
func Ran(pid int, thread uint64) uint64 { return 0 }

// MainEnded is only for Linux.
func MainEnded(pid int) bool { return false }

// Copy is only for Linux.
func Copy(pid int, own [][2]uint64, loaded []Frame, regs []uint64) (func() []Stack, error) {
	return nil, errors.ErrUnsupported
}

// CopyThreads is only for Linux.
func CopyThreads(pid int, regs []uint64) ([]Thread, error) { return nil, errors.ErrUnsupported }
