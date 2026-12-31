package agent

import (
	"net"
	"syscall"
)

// peer returns the process at the other end, or 0.
func peer(c *net.UnixConn) (pid int) {
	const solLocal, localPeerPID = 0, 2
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	raw.Control(func(fd uintptr) {
		pid, _ = syscall.GetsockoptInt(int(fd), solLocal, localPeerPID)
	})
	return pid
}
