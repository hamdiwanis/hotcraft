package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// restart starts the program again because the user asked for it.
func (r *runner) restart() error {
	if r.pid != 0 {
		r.say("✗", "%v", errNotOurs)
		return nil
	} else if r.ordered || r.first != nil {
		return nil
	}
	r.note(control.Event{Event: "restarting", Message: "restarting", Reasons: []string{"you asked for it"}, Diagnostics: r.standing})
	r.wait(r.s.Abort) // one may hang
	defer r.trying()()
	saved := time.Now()
	if !r.accept() {
		return nil
	}
	return r.startAgain(saved, true)
}

// trying is for a restart. The returned function is for its end: what was saved
// meanwhile is only handled if the program has started. If a mistake is in the
// way, trying again waits for the next save.
func (r *runner) trying() (done func()) {
	seen, starts := maps.Clone(r.seen), r.starts
	for f := range r.unmade {
		seen[f] = ""
	}
	r.blamed = false
	return func() {
		if r.starts != starts {
			known, used := maps.Clone(r.writes), r.s.Files()
			if r.writes == nil {
				r.writes = map[string]bool{}
			}
			maps.Copy(r.writes, r.doubted)
			r.owed = maps.Clone(r.doubted)
			maps.DeleteFunc(r.owed, func(f string, _ bool) bool { return known[f] && !slices.Contains(used, f) }) // another build won't help
			if len(r.writes) > len(known) || r.hold.on && !r.hold.now {
				r.recall()
			}
			return
		}
		late := diff(seen, r.seen)
		if len(late) == 0 {
			return
		}
		if r.owed == nil {
			r.owed = map[string]bool{}
		}
		maps.Copy(r.owed, late)
		if !r.blamed || r.hold.on && !r.hold.now {
			r.recall()
		}
	}
}

// recall has the next look handle what a failed restart has left.
func (r *runner) recall() {
	r.undone(r.owed)
	r.owed, r.quiet = nil, 0
}

// undone has the next look handle files that it took for handled.
func (r *runner) undone(files map[string]bool) {
	for f := range files {
		r.seen[f] = ""
	}
}

// refusal is why a save needs a restart. If another file is saved during the
// build for it, as when an editor saves several files, the program may take both.
// So the restart is put off once, and the next look tries that.
type refusal struct {
	reasons []string
	late    []string // what was saved then
}

// insisted is for a restart that the user asks for during the build for one.
func (r *runner) insisted() { r.loop, r.refusal = false, nil }

func (r *runner) putOff(late []string) bool {
	if r.refusal == nil || r.refusal.late != nil || !r.alive {
		return false
	}
	r.refusal.late = late
	return true
}

// accept takes note of what was saved until now. It returns false if the
// generate command failed.
func (r *runner) accept() bool {
	now := r.state(fresh)
	now, changed := r.settle(now, diff(r.seen, now))
	now, _, made := r.generate(now, changed)
	if made {
		r.seen, r.noticed, r.quiet = now, time.Time{}, 0
	}
	return made
}

// usual says that a restart has ended what hcc deoptimize did to these files.
func (r *runner) usual(plain []string) {
	if len(plain) > 0 {
		r.say("·", "%s: with the usual optimisation again", files(plain, 0, false))
	}
}

// again starts the program again with everything that was saved so far. It
// takes the changes along without a build. If that isn't possible, the build
// command has to run. saved is when that was asked for.
func (r *runner) again(saved time.Time) error { return r.startAgain(saved, false) }

// anyway means that a mistake in the source is the build command's to tell: it may
// have other options by now, and hcc only knows those of the last build.
func (r *runner) startAgain(saved time.Time, anyway bool) error {
	r.stuck = nil
	if r.first != nil {
		return r.askFirst()
	}
	if r.command != "" && (r.several() || os.Getenv("HOTCRAFT_RESTART") == "build" || len(r.unbuiltRecipes()) > 0) {
		return r.rebuild(saved)
	}
	defer r.trying()()
	defer func() { r.tried = time.Now() }()
	r.team.away(r)
	defer r.team.back(r)
	if r.command != "" {
		if err := r.lock(syscall.LOCK_SH, false); err != nil {
			return err
		}
		defer r.unlock()
	}
	was, plain := r.alive, r.s.Deoptimized()
	t := time.Now()
	stop := func() (err error) {
		r.onMain(func() { err = r.giveWay() })
		return err
	}
	start := func(ctx context.Context) error { return r.s.Again(ctx, r.args, stop) }
	if r.several() {
		start = r.s.Check
	}
	err := r.lately(&saved, start)
	r.addNew()
	if errors.Is(err, errReturned) || errors.Is(err, errStopped) {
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
	case err == nil && r.several(): // it can't run twice at the same time
		return r.replace(saved)
	case err == nil:
		r.starts++
		r.started, r.alive, r.launch = true, true, launch{}
		r.team.current(r)
		r.restarted(saved, was)
		if r.verbose {
			r.say("·", "started with the changes in %v, without a build", time.Since(t).Round(time.Millisecond))
		}
		r.usual(plain)
		if r.s.Ahead {
			r.unbuilt()
		}
		r.wait(r.s.Describe)
		return nil
	case len(bad) > 0 && (r.command == "" || !anyway):
		return r.failed(r.outcome(nil, err, nil, 0), "compile error\n%s", bad[0].Output)
	case r.command != "":
		if r.verbose {
			r.say("·", "this needs a build: %s", strings.Join(reasons(err), "\n"))
		}
		return r.rebuild(saved)
	case errors.Is(err, session.ErrRebuilt):
		err = r.lately(&saved, func(ctx context.Context) error {
			_, err := r.read(ctx)
			return err
		})
		if err == nil {
			return r.replace(saved)
		} else if errors.Is(err, errStopped) {
			return nil
		} else if errors.As(err, &ended{}) {
			return err
		}
	}
	e := r.outcome(nil, err, nil, 0)
	defer func() { r.blamed = false }() // what else was saved may not need a build
	return r.failed(e, "not restarted: build the program again; %s\n%s", r.still(), strings.Join(e.Reasons, "\n"))
}

// lately does work with the files as they are, and starts over when one of them
// is saved. The time of the last save goes to saved. If a signal comes first,
// the main loop has to handle it.
func (r *runner) lately(saved *time.Time, work func(ctx context.Context) error) error {
	for {
		err := r.during(r.used(), work)
		switch {
		case errors.Is(err, session.ErrStale):
			if !r.accept() {
				return errStopped
			}
			r.loop, *saved = false, lastSave(r.s.Files(), *saved)
		case errors.Is(err, errStopped) && !r.signalled(): // the program ended
			if err := r.ending(); err != nil {
				return err
			}
		default:
			return err
		}
	}
}

// giveWay ends the old program, if it still has to.
func (r *runner) giveWay() error {
	if r.returned() {
		return errReturned
	}
	if err := r.stop(); err != nil {
		return err
	}
	if _, err := r.team.turn(r); err != nil {
		return err
	}
	r.tty.restore()
	return nil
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
	if waited, err := r.team.turn(r); err != nil {
		return err
	} else if waited && r.command != "" && r.s.Rebuilt() {
		return r.rebuild(saved)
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
	if r.alive && r.unfit == r.s.Conn.PID {
		return "the program goes on with a library that may not fit it, so don't rely on what it does"
	}
	if r.alive {
		return "the program goes on with its old code"
	}
	return whatNext(r.hold.on, "the next save") + " tries again"
}
