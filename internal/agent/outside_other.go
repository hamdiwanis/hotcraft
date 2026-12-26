//go:build !linux

package agent

// alone returns false: on this system the agent looks itself.
func alone(pid int) bool { return false }

func filters(pid, tid int) int { return 0 }

func (a *Conn) restricted() bool { return false }

func (a *Conn) met(tid int) {}
