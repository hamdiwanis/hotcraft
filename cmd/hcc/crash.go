package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// crashed looks for a thread that crashed. It waits then, and the next save
// lets it go on.
func (r *runner) crashed() {
	var c *session.Crash
	if r.wait(func() { c = r.s.Crashed() }); c != nil {
		r.waits(c)
	}
}

func (r *runner) waits(c *session.Crash) {
	if r.ordered && c.Hopeless == "" {
		c.Hopeless = "it was told to end"
	}
	if c.Hopeless != "" {
		// It ends now, and over says the rest.
		r.hopeless = c
		if r.s.Drop(c); r.kill != nil {
			r.kill = time.After(patience) // the system may write a core file first
		}
		return
	}
	if len(r.crashes) == 0 {
		// Ctrl-C has to work while it waits.
		r.mode = openTerminal()
		r.tty.restore()
	}
	r.crashes = append(r.crashes, c)
	next := "It waits. " + whatNext(r.hold.on, "The next save") + " goes on from here"
	if len(r.crashes) > 1 {
		next = "It waits like the one before"
	}
	r.tell(control.Event{Event: "crashed", Signal: c.Signal.String()}, "✗", "%s\n%s", what(c, r.verbose), next)
}

// what describes a crash.
func what(c *session.Crash, verbose bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "the program crashed (%v", c.Signal)
	if c.Overflow {
		b.WriteString(", the stack is full")
	}
	b.WriteString(")")
	link := " in "
	if c.Library != "" {
		b.WriteString(link + list([]string{c.Library}, verbose))
		link = ", called by "
	}
	for i, p := range c.Calls {
		if i == 3 && !verbose {
			break
		}
		b.WriteString(link + list([]string{p.Func}, verbose))
		if p.File != "" {
			fmt.Fprintf(&b, " at %s:%d", filepath.Base(p.File), p.Line)
		}
		link = ", called by "
	}
	return b.String()
}

// goOn lets the crashed threads go on, all or none of them.
func (r *runner) goOn(plan func(*session.Crash) (*session.Way, error)) error {
	var ways []*session.Way
	for _, c := range r.crashes {
		var w *session.Way
		var err error
		if r.wait(func() { w, err = plan(c) }); err != nil {
			return err
		}
		ways = append(ways, w)
	}
	r.crashes = nil
	r.mode.restore()
	for _, w := range ways {
		var err error
		if r.wait(func() { err = r.s.GoOn(w) }); err != nil {
			return err
		}
		text := "the program goes on: %s runs again"
		if w.Left {
			text = "the program goes on: left %s without running it again"
		}
		r.tell(control.Event{Event: "continued", Functions: []string{w.Func}}, "●", text, list([]string{w.Func}, r.verbose))
	}
	return nil
}

// leave ends the run while the program waits after a crash.
func (r *runner) leave(sig syscall.Signal) error {
	code := 128 + int(sig)
	if r.command == "" && sig == syscall.SIGINT {
		code = 128 + int(r.crashes[0].Signal)
	}
	r.drop()
	r.end(sig)
	return ended{code}
}
