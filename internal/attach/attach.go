// Package attach loads hotcraft's agent into a program that is already running.
package attach

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

// agentName is what the agent's thread and its library are called.
const agentName = "hotcraft"

// IsAgent reports whether a file that a process has mapped is the agent.
func IsAgent(path string) bool {
	return strings.Contains(path, "/memfd:"+agentName) || strings.Contains(path, "/hotcraft/agent-")
}

var (
	errPatched = errors.New("its code isn't the same as in its file any more: hcc has edited it before, or a debugger has set breakpoints. Start it again")
)

// edited says that another hcc is editing the program.
func edited(n *agent.Note) error {
	if n == nil {
		return errors.New("hcc is already editing this program")
	}
	return fmt.Errorf("hcc is already editing this program (pid %d)", n.PID)
}

// last chooses between a note and one that may be in some memory.
func last(n *agent.Note, memory []byte) *agent.Note {
	if m, ok := agent.FindNote(memory); ok && (n == nil || !n.Changed() && (m.Changed() || m.At.After(n.At))) {
		return &m
	}
	return n
}

// left fails if an hcc that has ended left the program changed.
func left(n *agent.Note) error {
	if n == nil || !n.Changed() {
		return nil
	}
	at := agent.When(n.At)
	did := "counted calls in it for hcc ran at " + at
	if all := len(n.Patched) + n.More; all > 0 {
		did = "patched it at " + at
		if some := n.Patched[:min(len(n.Patched), 5)]; len(some) > 0 {
			did += ": " + strings.Join(some, ", ")
			if more := all - len(some); more > 0 {
				did += fmt.Sprintf(" and %d more", more)
			}
		}
	}
	did = strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, did)
	return fmt.Errorf("an hcc that has ended (pid %d) %s. Only that one knew what the program runs now, so start the program again", n.PID, did)
}

// Target is a running program that hotcraft didn't start.
type Target struct {
	PID     int
	Exe     string        // the file it was started from
	Stopped time.Duration // how long it stood still to load the agent
	Note    *agent.Note   // what an earlier hcc has left there; may be nil

	target
}

var errNamespace = errors.New("the program runs in a PID namespace of its own, most likely a container. Run hcc in there")

// greet waits until the agent is there. An agent that finds nobody ends.
func greet(ctx context.Context, c net.Conn, pid int) (*agent.Conn, error) {
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	stop := context.AfterFunc(ctx, func() { c.SetReadDeadline(time.Now()) })
	a, err := agent.Greet(c)
	if !stop() {
		err = context.Cause(ctx)
	}
	if err == nil && a.PID != uint64(pid) { // hcc would look into another program
		err = errNamespace
	}
	if err == nil {
		return a, c.SetReadDeadline(time.Time{})
	}
	c.Close()
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, errors.New("the program doesn't load the agent: it may still be loading another library")
	}
	return nil, err
}
