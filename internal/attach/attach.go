// Package attach loads hotcraft's agent into a program that is already running.
package attach

import (
	"errors"
	"net"
	"os"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

// agentName is what the agent's thread and its library are called.
const agentName = "hotcraft"

var (
	errEdited  = errors.New("hcc is already editing this program")
	errPatched = errors.New("its code isn't the same as in its file any more: hcc has edited it before, or a debugger has set breakpoints. Start it again")
)

// Target is a running program that hotcraft didn't start.
type Target struct {
	PID     int
	Exe     string        // the file it was started from
	Stopped time.Duration // how long it stood still to load the agent

	target
}

// greet waits until the agent is there.
func greet(c net.Conn) (*agent.Conn, error) {
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	a, err := agent.Greet(c)
	if err == nil {
		return a, c.SetReadDeadline(time.Time{})
	}
	c.Close()
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, errors.New("the program doesn't load the agent: it may still be loading another library")
	}
	return nil, err
}
