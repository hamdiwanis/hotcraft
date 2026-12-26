package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// crashed looks for threads that crashed. They wait then, and the next save
// lets them go on.
func (r *runner) crashed() { r.crashedUpTo(math.MaxInt) }

func (r *runner) crashedUpTo(most int) {
	first := len(r.crashes)
	var hopeless *session.Crash
	for range most {
		var c *session.Crash
		if r.wait(func() { c = r.s.Crashed() }); c == nil {
			break
		}
		if r.ordered && c.Hopeless == "" {
			c.Hopeless = "it was told to end"
		}
		if c.Hopeless != "" {
			hopeless = c
			break
		}
		r.crashes = append(r.crashes, c)
	}
	if first == 0 && len(r.crashes) > 0 {
		// Ctrl-C has to work while it waits.
		r.mode = openTerminal()
		r.tty.restore()
	}
	for _, alike := range groups(r.crashes[first:], func(c *session.Crash) string { return where(c, r.verbose) }) {
		who, next := "the program", "It waits"
		if n := len(alike); n > 1 {
			who, next = fmt.Sprintf("%d threads", n), "They wait"
		}
		if first == 0 {
			next += ". " + whatNext(r.hold.on, "The next save") + " goes on from here"
		} else {
			next += " like the one before"
		}
		first += len(alike)
		r.tell(control.Event{Event: "crashed", Signal: alike[0].Signal.String()}, "✗", "%s %s\n%s", who, where(alike[0], r.verbose), next)
	}
	if hopeless != nil {
		// It ends now, and over says the rest.
		r.hopeless = hopeless
		if r.s.Drop(hopeless); r.kill != nil {
			r.kill = time.After(patience) // the system may write a core file first
		}
	}
}

// groups puts together what has the same key, in the order of the first ones.
func groups[T any](all []T, key func(T) string) (out [][]T) {
	at := map[string]int{}
	for _, v := range all {
		k := key(v)
		i, ok := at[k]
		if !ok {
			i, out = len(out), append(out, nil)
			at[k] = i
		}
		out[i] = append(out[i], v)
	}
	return out
}

// what describes a crash.
func what(c *session.Crash, verbose bool) string { return "the program " + where(c, verbose) }

func where(c *session.Crash, verbose bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "crashed (%v", c.Signal)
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
	for _, alike := range groups(ways, func(w *session.Way) string { return fmt.Sprint(w.Left, w.Func) }) {
		for _, w := range alike {
			var err error
			if r.wait(func() { err = r.s.GoOn(w) }); err != nil {
				return err
			}
		}
		threads := ""
		if len(alike) > 1 {
			threads = fmt.Sprintf(" in %d threads", len(alike))
		}
		w, text := alike[0], "the program goes on: %s runs again%s"
		if w.Left {
			text = "the program goes on: left %s%s without running it again"
		}
		r.tell(control.Event{Event: "continued", Functions: []string{w.Func}}, "●", text, list([]string{w.Func}, r.verbose), threads)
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
