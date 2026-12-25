package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// clients are the commands that talk to a running hcc.
var clients = map[string]func(args []string) error{
	"status":     showStatus,
	"restart":    askRestart,
	"deoptimize": askDeoptimize,
	"optimize":   askOptimize,
	"ran":        askRan,
}

// fatal is an error of a request that also ends the run.
type fatal struct{ error }

func (f fatal) Unwrap() error { return f.error }

// request carries out what another terminal or an editor asks for. The run
// goes on after an error, unless it is fatal.
func (r *runner) request(q control.Request) (any, error) {
	switch q.Cmd {
	case "status", "watch":
		return r.status(), nil
	case "restart":
		if r.building {
			return nil, errors.New("a build is under way already, and the program restarts after it")
		}
		if err := r.restart(); err != nil {
			return nil, fatal{err}
		}
		if r.latest.Event != "restarted" {
			return nil, errors.New(r.latest.Text)
		}
		return r.latest, nil
	case "ran-stop":
		return r.ran(q)
	case "deoptimize", "optimize":
		return r.optimise(q)
	}
	return nil, fmt.Errorf("this hcc has no command %q", q.Cmd)
}

// answer returns an error if the run is over.
func (r *runner) answer(c *control.Call) error {
	if c.Cmd == "ran-start" {
		r.watchCalls(c)
		return nil
	}
	reply, err := r.request(c.Request)
	var f fatal
	if errors.As(err, &f) {
		c.Answer(nil, fmt.Errorf("hcc ended: %w", err))
		return f.error
	}
	c.Answer(reply, retry(err))
	return nil
}

// retry words what a debugger prevents for a command instead of a save.
func retry(err error) error {
	if !errors.As(err, new(*session.Debugger)) {
		return err
	}
	return errors.New(strings.Replace(err.Error(), "save again", "try again", 1))
}

func (r *runner) status() control.Status {
	st := control.Status{HCC: os.Getpid(), Program: r.args[0], Args: r.args[1:], Build: r.command, State: "waiting", Files: len(r.seen), Patched: r.patched, Deoptimized: r.s.Deoptimized()}
	if p, err := filepath.Abs(st.Program); err == nil {
		st.Program = p
	}
	if r.alive {
		st.State, st.PID = "running", int(r.s.Conn.PID)
	}
	if r.building {
		st.State = "building"
	}
	if r.latest.Event != "" {
		st.Last = &r.latest
	}
	return st
}

// tell says something that watchers get as an event of its own kind.
func (r *runner) tell(e control.Event, mark, format string, args ...any) {
	e.Mark, e.Text = mark, fmt.Sprintf(format, args...)
	write(mark, e.Text)
	r.latest = e
	r.control.Emit(e)
}

// outcome is the event for what a save led to.
func (r *runner) outcome(res *session.Result, err error, changed map[string]bool, took time.Duration) control.Event {
	e := control.Event{Files: slices.Sorted(maps.Keys(changed)), Milliseconds: took.Milliseconds()}
	bad := mistakes(err)
	switch {
	case len(bad) > 0:
		e.Event = "error"
		for _, ce := range bad {
			for _, d := range control.Diagnostics(ce.Output, ce.Dir) {
				if !slices.Contains(e.Diagnostics, d) {
					e.Diagnostics = append(e.Diagnostics, d)
				}
			}
		}
	case err != nil:
		e.Event, e.Reasons = "refused", reasons(err)
	case len(res.Patched) == 0 && len(res.Away) > 0:
		e.Event, e.Files = "away", res.Away
	case len(res.Patched) == 0:
		e.Event, e.Kept = "unchanged", res.Kept
	default:
		e.Event, e.Functions, e.Added, e.Kept = "patched", res.Patched, res.Added, res.Kept
	}
	return e
}

func reasons(err error) []string {
	var re *link.Restart
	if errors.As(err, &re) {
		return re.Reasons
	}
	return []string{err.Error()}
}

// mistakes returns the output of every compiler that failed.
func mistakes(err error) []*session.CompileError {
	switch e := err.(type) {
	case *session.CompileError:
		return []*session.CompileError{e}
	case interface{ Unwrap() []error }:
		var out []*session.CompileError
		for _, err := range e.Unwrap() {
			out = append(out, mistakes(err)...)
		}
		return out
	}
	return nil
}

// restart starts the program again because the user asked for it: a new build
// of it with -build, and the same one without.
func (r *runner) restart() error {
	if r.pid != 0 {
		why := "hcc didn't start this program, so it can't restart it"
		r.tell(control.Event{Event: "refused", Reasons: []string{why}}, "✗", "%s", why)
		return nil
	}
	if r.command != "" {
		now := stamps(r.s.Files())
		r.seen, _ = r.settle(now, diff(r.seen, now))
		return r.rebuild(time.Now())
	}
	t := time.Now()
	if exe := r.args[0]; r.s.Changed(exe) {
		if _, err := r.s.Read(r.db, exe); err != nil {
			if !r.alive {
				return err
			}
			r.tell(control.Event{Event: "refused", Reasons: reasons(err)}, "✗", "%v; the program goes on", err)
			return nil
		}
	}
	lost := "What it had in memory is gone"
	if len(r.patched) > 0 {
		lost += ", and so are the patches"
	}
	if r.alive {
		r.end(syscall.SIGTERM)
	}
	if err := r.start(); err != nil || !r.alive {
		return err
	}
	r.addNew()
	r.restarted(t, ". "+lost)
	r.warn()
	return nil
}

func (r *runner) restarted(since time.Time, more string) {
	took := time.Since(since)
	r.tell(control.Event{Event: "restarted", PID: int(r.s.Conn.PID), Milliseconds: took.Milliseconds()},
		"●", "restarted · pid %d · %.1fs%s", r.s.Conn.PID, took.Seconds(), more)
}

// pressed reports whether SIGQUIT ended the program because of Ctrl-\. hcc
// gets that too, maybe a moment later, and starts the program again.
func (r *runner) pressed() bool {
	if r.command != "" && time.Since(r.quitAt) < 10*time.Second {
		return true // the program was slow to end, and the build failed meanwhile
	}
	select {
	case sig := <-r.quit:
		select {
		case r.quit <- sig:
		default:
		}
		return true
	case <-time.After(100 * time.Millisecond):
		return false
	}
}

// sessions returns the running ones, or only the one that pid belongs to: the
// program or its hcc. The error is about others that may count too.
func sessions(pid int) (found []control.Session, states []control.Status, err error) {
	all := control.Sessions()
	if i := slices.IndexFunc(all, func(s control.Session) bool { return s.PID == pid }); i >= 0 {
		all = all[i : i+1] // the others may be slow to answer
	}
	for _, s := range all {
		var st control.Status
		switch e := s.Call("status", nil, &st, 10*time.Second); {
		case errors.Is(e, control.ErrGone):
		case e != nil:
			err = errors.Join(err, e)
		case pid != 0 && (pid == st.HCC || pid == st.PID):
			return []control.Session{s}, []control.Status{st}, nil
		case pid == 0:
			found, states = append(found, s), append(states, st)
		}
	}
	if len(found) == 0 && err == nil {
		err = errors.New("no program runs under hcc; start one with hcc run")
		if pid != 0 {
			err = fmt.Errorf("no program with pid %d runs under hcc", pid)
		}
	}
	return found, states, err
}

// choose returns the one hcc that runs, or the one of pid.
func choose(pid int) (control.Session, error) {
	found, states, err := sessions(pid)
	if err != nil {
		return control.Session{}, err
	}
	if len(found) > 1 {
		text := "several programs run under hcc; choose one with -pid:"
		for _, st := range states {
			text += "\n" + title(st)
		}
		return control.Session{}, errors.New(text)
	}
	return found[0], nil
}

func title(st control.Status) string {
	pid := st.PID
	if pid == 0 {
		pid = st.HCC
	}
	return fmt.Sprintf("%d  %s", pid, strings.Join(append([]string{st.Program}, st.Args...), " "))
}

// pidFlag reads the arguments of a command that has no other ones.
func pidFlag(cmd string, args []string) int {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	pid := fs.Int("pid", 0, "")
	fs.Parse(args)
	if fs.NArg() > 0 {
		fs.Usage()
		os.Exit(2)
	}
	return *pid
}

func showStatus(args []string) error {
	_, states, err := sessions(pidFlag("status", args))
	for _, st := range states {
		fmt.Print(describe(st))
	}
	return err
}

func describe(st control.Status) string {
	state := map[string]string{
		"running":  "running",
		"building": "building, then it restarts",
		"waiting":  "not running; the next save builds and starts it",
	}[st.State]
	patched := "nothing"
	if len(st.Patched) > 0 {
		patched = strings.Join(st.Patched, ", ")
	}
	text := fmt.Sprintf("%s\n  %s · %d files watched\n  patched since it started: %s\n", title(st), state, st.Files, patched)
	if len(st.Deoptimized) > 0 {
		text += fmt.Sprintf("  without optimisation: %s\n", files(st.Deoptimized, 0, false))
	}
	if l := st.Last; l != nil && (l.Event == "error" || l.Event == "refused" || l.Event == "crashed") {
		text += "  last: " + strings.ReplaceAll(l.Text, "\n", "\n        ") + "\n"
	}
	return text
}

func askRestart(args []string) error {
	s, err := choose(pidFlag("restart", args))
	if err != nil {
		return err
	}
	var e control.Event
	if err := s.Call("restart", nil, &e, 0); err != nil {
		return err
	}
	fmt.Println(e.Text)
	return nil
}
