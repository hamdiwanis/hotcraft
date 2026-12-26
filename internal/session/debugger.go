package session

import (
	"runtime"
	"time"
)

// Debugger is the error for a save that a debugger is in the way of. A restart is no answer to it.
type Debugger struct{ Why string }

func (e *Debugger) Error() string { return e.Why }

// Suspended reports whether a signal or a debugger has stopped a process.
func Suspended(pid int) bool { return stopped(pid) }

// Debugged may be called at any time.
func (s *Session) Debugged() bool { return s.Conn != nil && traced(int(s.Conn.PID)) }

// Silent reports whether the program should have answered by now. It may be called at any time.
func (s *Session) Silent() bool { return s.Conn != nil && s.Conn.Waiting() > time.Second }

// Halted reports whether hcc waits for a program that a debugger or a signal has stopped. It may be called at any time.
func (s *Session) Halted() bool {
	return s.Silent() && (s.Debugged() || stopped(int(s.Conn.PID)))
}

// Stopped reports whether one of them has stopped the program. It may be called at any time.
func (s *Session) Stopped() bool {
	return s.Conn != nil && stopped(int(s.Conn.PID)) || s.Halted()
}

// quiet stops threads with a signal at which gdb and lldb don't stop the program.
func (s *Session) quiet(debugged bool) {
	if runtime.GOOS != "linux" || debugged == s.quieted {
		return
	}
	s.quieted = debugged
	if debugged {
		for _, sig := range []int{27, 26, 23} { // SIGPROF, SIGVTALRM, SIGURG
			if s.Conn.Signal(sig) == nil {
				return
			}
		}
	}
	s.Conn.Signal(0)
}
