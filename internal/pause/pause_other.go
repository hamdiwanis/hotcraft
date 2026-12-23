//go:build !linux

package pause

import "os/exec"

// New returns nil: on this system the agent stops threads itself.
func New(pid, except int) Pauser { return nil }

// Wait waits for a program to end.
func Wait(cmd *exec.Cmd) error { return cmd.Wait() }
