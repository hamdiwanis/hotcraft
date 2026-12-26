package main

import (
	"context"
	"errors"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/child"
	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// errStopped means that the main loop has something to handle first: a signal
// or the end of the program.
var errStopped = errors.New("stopped")

// listen takes the signals. Ctrl-C reaches the program too; hotcraft ends when
// it does. Ignoring the signal instead would make the program ignore it as well.
func (r *runner) listen() {
	r.intr, r.term, r.quit = make(chan os.Signal, 1), make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(r.intr, os.Interrupt)
	signal.Notify(r.term, ends()...)
	hearken()
	signal.Notify(r.quit, syscall.SIGQUIT)
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE) // go on if nobody reads the output any more
}

// ends returns the signals that end hcc with its program.
func ends() []os.Signal {
	if signal.Ignored(syscall.SIGHUP) { // nohup
		return []os.Signal{syscall.SIGTERM}
	}
	return []os.Signal{syscall.SIGTERM, syscall.SIGHUP}
}

var (
	leaving = make(chan struct{}) // closed when one of them has come
	unread  atomic.Bool           // and nobody read a message after that
	hearken = sync.OnceFunc(func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, ends()...)
		go func() { <-sig; close(leaving) }()
	})
)

// utter writes a message. That waits as long as a pipe is full or a terminal is held with Ctrl-S, but not when hcc has to end.
func utter(to io.Writer, line string) {
	if unread.Load() {
		return
	}
	done := make(chan struct{})
	go func() { defer close(done); io.WriteString(to, line) }()
	select {
	case <-done:
		return
	case <-leaving:
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		unread.Store(true)
	}
}

// home makes the session's folder again if it was deleted, as programs that
// clean the folder for temporary files do.
func (r *runner) home() error {
	if r.s == nil {
		return nil
	}
	err := r.s.Restore()
	r.control.Again()
	return err
}

// insist ends an attached hcc if a signal hasn't done that in time, such as when nobody reads what hcc says. The program goes on, as if hcc was killed.
func (r *runner) insist() {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, append(ends(), os.Interrupt)...)
	<-sig
	time.Sleep(patience)
	go r.say("·", "pid %d goes on with the code it has now", r.pid)
	session.Clean()
	os.Exit(0)
}

// during does work that can take long. The work's ctx ends when there is
// something else to handle first, or when files, if given, have changed.
func (r *runner) during(files map[string]string, work func(ctx context.Context) error) error {
	if r.signalled() {
		return r.stopped()
	}
	if err := r.home(); err != nil {
		return err
	}
	r.vacant = r.up && !r.started
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	save, newer := session.Newer(ctx)
	here, leave := r.receive()
	defer leave()
	done, facts := make(chan error, 1), r.facts()
	go func() { done <- work(save) }()
	paths, news := slices.Collect(maps.Keys(files)), 0
	var late <-chan time.Time
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	began, told := time.Now(), false
	for {
		select {
		case err := <-done:
			if err != nil && (!r.started || r.pid != 0) && r.signalled() && !errors.As(err, &ended{}) {
				return r.stopped()
			}
			return err
		case f := <-here:
			f()
		case c := <-r.control.Asks():
			c.Answer(r.status(c.Request, facts))
		case c := <-r.requests():
			r.later(c, facts)
		case <-late:
			session.Clean()
			return r.stopped()
		case <-tick.C:
		}
		if ctx.Err() == nil && r.interrupted() {
			cancel(errStopped)
			if r.s == nil { // nothing runs that could be left half changed
				late = time.After(2 * child.Grace)
			}
		}
		r.pass(began, &told)
		if files != nil && save.Err() == nil && news != watched().News() {
			news = watched().News()
			if len(diff(files, stamps(paths))) > 0 {
				r.noticed = time.Now()
				newer()
			}
		}
	}
}

// receive has the loop that calls it do what onMain gets.
func (r *runner) receive() (here chan func(), leave func()) {
	was := r.here
	here = make(chan func())
	r.here = here
	return here, func() { r.here = was }
}

// onMain runs f in the main loop, for work that during or wait does.
func (r *runner) onMain(f func()) {
	if r.here == nil {
		f()
		return
	}
	done := make(chan struct{})
	r.here <- func() {
		defer close(done)
		f()
	}
	<-done
}

// wait runs f, which takes as long as something has the program stopped, and
// maybe a compile, which ends when there is something else to handle first.
func (r *runner) wait(f func()) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	here, leave := r.receive()
	defer leave()
	facts, undo, done := r.facts(), r.s.Until(ctx), make(chan struct{})
	go func() {
		defer close(done)
		defer undo()
		f()
	}()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	began, told := time.Now(), false
	for {
		select {
		case <-done:
			return
		case f := <-here:
			f()
		case c := <-r.control.Asks():
			c.Answer(r.status(c.Request, facts))
		case c := <-r.requests():
			r.later(c, facts)
		case <-tick.C:
			if ctx.Err() == nil && r.interrupted() {
				cancel(errStopped)
			}
			r.pass(began, &told)
		}
	}
}

// requests are those that come during work. They wait for its end, which comes
// sooner if one of them is hcc restart.
func (r *runner) requests() <-chan *control.Call {
	if !r.up {
		return nil
	}
	return r.control.Calls()
}

func (r *runner) later(c *control.Call, facts control.Status) {
	if c.Cmd == "status" || c.Cmd == "watch" {
		c.Answer(r.status(c.Request, facts))
		return
	}
	r.hold.calls = append(r.hold.calls, c)
}

func (r *runner) toRestart() bool {
	return r.pid == 0 && slices.ContainsFunc(r.hold.calls, func(c *control.Call) bool { return c.Cmd == "restart" })
}

func (r *runner) interrupted() bool {
	select {
	case <-r.leftAlone():
		return true
	default:
	}
	return r.signalled() || r.started && len(r.s.Done) > 0 || r.alive && r.s.Ended()
}

// pass is for while the program may not answer. It has to get the signal that
// ends the run, and hcc lets go of one that it didn't start.
func (r *runner) pass(began time.Time, told *bool) {
	if r.s == nil {
		return
	}
	if n := r.s.Left(); n > 0 && !r.patient && !r.building && time.Since(began) > time.Second {
		r.patient = true
		r.say("·", "compiling every file once first: %d to go", n)
	}
	if !r.started {
		return
	}
	silent := r.alive && r.s.Silent()
	switch {
	case !silent || *told:
	case r.s.Halted():
		*told = true
		by := "a signal"
		if r.s.Debugged() {
			by = "a debugger"
		}
		r.say("·", "%s has stopped the program. hcc goes on when the program does", by)
	case r.s.Conn.Waiting() > patience && r.s.Conn.Loading():
		*told = true
		r.say("·", "the program is loading a library, or goes through the list of them. hcc goes on when that is done")
	}
	if r.pid == 0 && len(r.term) > 0 && len(r.crashes) == 0 {
		r.obey(<-r.term)
	}
	if silent && !r.ordered && r.signalled() {
		r.s.Conn.Cut(errStopped)
	}
	select {
	case <-r.kill:
		r.overdue()
	default:
	}
}

// signalled reports whether a signal came that ends the run, or restarts the
// program.
func (r *runner) signalled() bool {
	if r.started && r.pid == 0 && len(r.crashes) == 0 {
		select {
		case <-r.intr: // it is for the program, which may not even end then
		default:
		}
	}
	return r.ordered || r.toRestart() || len(r.term)+len(r.intr) > 0 || len(r.quit) > 0 && (r.started || r.s == nil || r.vacant)
}

// doomed reports whether a signal that ends the run has come.
func (r *runner) doomed() bool { return r.ordered || len(r.term) > 0 }

// stopped says how the run ends because of a signal, unless that is up to the
// main loop.
func (r *runner) stopped() error {
	if r.started {
		return errStopped
	}
	var sig os.Signal
	select {
	case sig = <-r.term:
	case sig = <-r.intr:
	default:
		if r.s != nil { // the program is to start again
			return errStopped
		}
		sig = <-r.quit
	}
	if r.pid != 0 {
		r.say("·", "pid %d goes on as it was", r.pid)
	}
	return ended{128 + int(sig.(syscall.Signal))}
}
