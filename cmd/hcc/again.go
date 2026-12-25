package main

import (
	"errors"
	"os"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// restart starts the program again because the user asked for it.
func (r *runner) restart() error {
	if r.pid != 0 {
		say("✗", "%v", errNotOurs)
		return nil
	}
	r.note(control.Event{Event: "restarting", Message: "restarting", Reasons: []string{"you asked for it"}, Diagnostics: r.standing})
	saved := time.Now()
	if !r.accept() {
		return nil
	}
	return r.again(saved)
}

// accept takes note of what was saved until now. It returns false if the
// generate command failed.
func (r *runner) accept() bool {
	now := fresh(r.s.Files())
	now, changed := r.settle(now, diff(r.seen, now))
	now, _, made := r.generate(now, changed)
	if made {
		r.seen, r.noticed, r.quiet = now, time.Time{}, 0
	}
	return made
}

// usual says that a restart has ended what hcc deoptimize did to these files.
func usual(plain []string) {
	if len(plain) > 0 {
		say("·", "%s: with the usual optimisation again", files(plain, 0, false))
	}
}

// again starts the program again with everything that was saved so far. It
// takes the changes along without a build. If that isn't possible, the build
// command has to run. saved is when that was asked for.
func (r *runner) again(saved time.Time) error {
	if r.command != "" && (r.script() || os.Getenv("HOTCRAFT_RESTART") == "build") {
		return r.rebuild(saved)
	}
	was, plain := r.alive, r.s.Deoptimized()
	t := time.Now()
	stop := func() error {
		if r.returned() {
			return errReturned
		}
		if err := r.stop(); err != nil {
			return err
		}
		r.tty.restore()
		return nil
	}
	start := func() error { return r.s.Again(r.args, stop) }
	if r.script() {
		start = r.s.Check
	}
	err := start()
	for errors.Is(err, session.ErrStale) {
		if !r.accept() {
			return nil
		}
		r.loop = false
		err = start()
	}
	r.addNew()
	if errors.Is(err, errReturned) {
		return nil
	}
	if errors.As(err, &ended{}) {
		return err
	}
	bad := mistakes(err)
	if len(bad) > 0 || err != nil && r.command == "" {
		if err := r.ending(); err != nil {
			return err
		}
	}
	switch {
	case err == nil && r.script(): // it can't run twice at the same time
		return r.replace(saved)
	case err == nil:
		r.started, r.alive, r.quitAt, r.waiting, r.ordered = true, true, time.Time{}, false, false
		r.restarted(saved, was)
		if r.verbose {
			say("·", "started with the changes in %v, without a build", time.Since(t).Round(time.Millisecond))
		}
		usual(plain)
		if r.s.Ahead && !r.ahead {
			r.ahead = true
			say("·", "%s on disk is still the old build: build it yourself before you run it without hcc", r.exe)
		}
		r.wait(r.s.Describe)
		return nil
	case len(bad) > 0:
		return r.failed(r.outcome(nil, err, nil, 0), "compile error\n%s", bad[0].Output)
	case r.command != "":
		if r.verbose {
			say("·", "this needs a build: %s", strings.Join(reasons(err), "\n"))
		}
		return r.rebuild(saved)
	case errors.Is(err, session.ErrRebuilt):
		if _, err = r.s.Read(r.db, r.exe); err == nil {
			return r.replace(saved)
		}
	}
	e := r.outcome(nil, err, nil, 0)
	return r.failed(e, "not restarted: build the program again; %s\n%s", r.still(), strings.Join(e.Reasons, "\n"))
}

var errReturned = errors.New("no restart")

// returned reports whether a restart isn't needed any more, because the call
// that it was for has returned, or has to wait for the next save.
func (r *runner) returned() bool {
	why := "the old code returned in the meantime"
	if len(r.crashes) > 0 {
		why = "the program waits after a crash"
	}
	if !r.loop || !r.alive {
		return false
	}
	if len(r.crashes) == 0 {
		gone := false
		if r.wait(func() { gone = r.s.Returned() }); !gone {
			return false
		}
	}
	r.tell(control.Event{Event: "unchanged", Diagnostics: r.standing}, "·", "no restart: %s", why)
	return true
}

// replace stops the program and starts the build read last.
func (r *runner) replace(saved time.Time) error {
	was := r.alive
	if err := r.stop(); err != nil {
		return err
	}
	err := r.start(func() { r.restarted(saved, was) })
	if err != nil && !errors.As(err, &ended{}) {
		return r.failed(control.Event{Event: "error"}, "%v; %s", err, r.still())
	}
	r.addNew()
	return err
}

func (r *runner) still() string {
	if len(r.crashes) > 0 {
		return "the program still waits"
	}
	if r.alive {
		return "the program goes on with its old code"
	}
	return whatNext(r.hold.on, "the next save") + " tries again"
}
