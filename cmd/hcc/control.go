package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

// clients are the commands that talk to a running hcc.
var clients = map[string]func(args []string) error{
	"status":     showStatus,
	"restart":    order("restart"),
	"retry":      order("retry"),
	"skip":       order("skip"),
	"patch":      order("patch"),
	"pause":      order("pause"),
	"resume":     order("resume"),
	"deoptimize": askDeoptimize,
	"optimize":   askOptimize,
	"ran":        askRan,
	"watch":      askWatch,
	"mcp":        askMCP,
}

// fatal is an error of a request that also ends the run.
type fatal struct{ error }

func (f fatal) Unwrap() error { return f.error }

var (
	errNotOurs = errors.New("hcc didn't start this program, so it can't restart it")
	errEnding  = errors.New("hcc is about to end: it got a signal")
)

// request carries out what another terminal or an editor asks for. The run
// goes on after an error, unless it is fatal.
func (r *runner) request(q control.Request) (any, error) {
	switch q.Cmd {
	case "status", "watch":
		if r.hold.on && !r.building {
			r.collect(r.unsaved())
		}
		return r.status(q, r.facts())
	}
	if r.doomed() {
		return nil, errEnding
	}
	switch q.Cmd {
	case "restart":
		if r.building {
			r.insisted()
			return nil, errors.New("a build is under way already, and the program restarts after it")
		}
		if r.first != nil {
			return nil, r.errAnother()
		}
		if err := r.restart(); err != nil {
			return nil, fatal{err}
		}
		if r.pid != 0 {
			return nil, errNotOurs
		}
		if r.toRestart() {
			return nil, errors.New("another hcc restart came before this one was done")
		}
		if r.latest.Event != "watching" && r.latest.Event != "starting" {
			return nil, errors.New(r.latest.Message)
		}
		return r.latest, nil
	case "ran-stop":
		return r.ran(q)
	case "deoptimize", "optimize":
		return r.optimise(q)
	case "retry", "skip":
		if r.alive && len(r.crashes) == 0 {
			r.crashed()
		}
		if len(r.crashes) == 0 {
			return nil, errors.New("the program isn't waiting after a crash")
		}
		plan := r.s.Skip
		if q.Cmd == "retry" {
			plan = func(c *session.Crash) (*session.Way, error) { return r.s.Plan(c, nil) }
		}
		if err := r.goOn(plan); err != nil {
			return nil, err
		}
		return r.latest, nil
	case "output":
		var args struct{ Lines int }
		if err := q.Args(&args); err != nil {
			return nil, err
		}
		text, err := r.output(args.Lines)
		return map[string]any{"output": text}, err
	case "result":
		return r.saves(q.Cmd)
	case "patch", "pause", "resume":
		return r.together(q.Cmd)
	}
	return nil, fmt.Errorf("this hcc has no command %q", q.Cmd)
}

// answer returns an error if the run is over.
func (r *runner) answer(c *control.Call) error {
	if r.postpone(c) {
		return nil
	}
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

// facts is the part of the status that the session knows, but can't say while
// it is at work.
func (r *runner) facts() (st control.Status) {
	if r.control == nil {
		return st
	}
	st.Deoptimized = r.s.Deoptimized()
	for _, f := range r.s.Patched() { // what crashed did run
		st.Patched = append(st.Patched, control.Function{Name: f.Name, File: f.File, Line: f.Line, Unrun: f.Unrun && len(r.crashes) == 0})
	}
	if r.alive {
		st.PID = int(r.s.Conn.PID)
		for _, m := range r.s.Rooms() {
			st.Memory = append(st.Memory, control.Memory(m))
		}
	}
	return st
}

// status completes the facts. It may be called at any time in the main loop.
func (r *runner) status(q control.Request, st control.Status) (any, error) {
	var args struct{ In []string }
	if err := q.Args(&args); err != nil {
		return nil, err
	}
	if len(args.In) > 0 && !r.within(args.In) {
		return nil, errors.New("the program is from another folder")
	}
	st.Version, st.HCC, st.Name, st.Program, st.Attached, st.Build = control.Version, os.Getpid(), r.name, r.exe, r.pid != 0, r.command
	st.State, st.Files, st.Diagnostics = "waiting", len(r.seen), r.standing
	if !r.script() {
		st.Args = r.args[1:]
	}
	if p, err := filepath.Abs(st.Program); err == nil {
		st.Program = p
	}
	attaching := r.pid != 0 && !r.started
	if attaching {
		st.PID = r.pid
	}
	if r.alive || attaching {
		if st.State = "running"; r.s.Stopped() {
			st.State = "stopped"
		}
	} else if r.started {
		st.State = "starting"
	}
	if len(r.crashes) > 0 {
		st.State = "crashed"
	}
	if r.building {
		st.State = "building"
	}
	st.Paused, st.Changed = r.hold.on, r.kept()
	if r.latest.Event != "" {
		st.Last = &r.latest
	}
	return st, nil
}

// within reports whether the program or one of its files is in one of the
// folders.
func (r *runner) within(dirs []string) bool {
	var starts []string
	for _, d := range dirs {
		starts = append(starts, filepath.Clean(d)+"/")
		if real, err := filepath.EvalSymlinks(d); err == nil {
			starts = append(starts, real+"/")
		}
	}
	in := func(path string) bool {
		return slices.ContainsFunc(starts, func(s string) bool { return strings.HasPrefix(path, s) })
	}
	if exe, err := filepath.Abs(r.exe); err == nil && in(exe) {
		return true
	}
	for f := range r.seen {
		if in(f) {
			return true
		}
	}
	return false
}

// tell says something that watchers get as an event of its own kind.
func (r *runner) tell(e control.Event, mark, format string, args ...any) {
	e.Mark, e.Message = mark, fmt.Sprintf(format, args...)
	r.write(mark, e.Message)
	r.note(e)
}

// note is tell for what the terminal doesn't show.
func (r *runner) note(e control.Event) {
	e = e.Stamp()
	e.Program = r.name
	switch e.Event {
	case "compile_error":
		if e.Errors == nil {
			e.Errors = []control.Diagnostic{}
		}
		fallthrough
	case "patched", "unchanged", "refused", "restarting", "error", "watching":
		r.standing = e.Diagnostics
	}
	r.latest = e
	if slices.Contains(outcomes, e.Event) && !(r.loop && e.Event == "unchanged") || e.Event == "starting" && r.came != nil {
		r.result = outcome{Event: e}
	} else {
		r.result.Then = append(r.result.Then, e)
	}
	r.control.Emit(e)
	r.inform(e)
}

// failed tells why something failed, and that the next save tries again if no
// program is left.
func (r *runner) failed(e control.Event, format string, args ...any) error {
	r.blamed = true
	r.tell(e, "✗", format, args...)
	if !r.alive {
		r.control.Emit(control.Event{Event: "waiting"})
	}
	return nil
}

func milliseconds(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// outcome is the event for what a save led to.
func (r *runner) outcome(res *session.Result, err error, changed map[string]bool, took time.Duration) control.Event {
	e := control.Event{Files: slices.Sorted(maps.Keys(changed)), Duration: milliseconds(took)}
	bad := mistakes(err)
	e.Diagnostics = r.diagnostics(bad)
	switch {
	case len(bad) > 0:
		e.Event = "compile_error"
	case err != nil:
		e.Event, e.Reasons = "refused", reasons(err)
	case len(res.Patched) == 0 && res.Stays != "":
		e.Event, e.Reasons = "refused", []string{r.stays(res)}
	case len(res.Patched) == 0 && len(res.Moved) > 0:
		e.Event, e.Functions, e.Moved, e.Set = "patched", res.Moved, res.Moved, res.Set
	case len(res.Patched) == 0 && len(res.Set) > 0:
		e.Event, e.Functions, e.Set, e.Kept, e.Unsure = "patched", []string{}, res.Set, res.Kept, r.unsure(res)
	case len(res.Patched) == 0:
		e.Event, e.Kept, e.Unsure = "unchanged", res.Kept, r.unsure(res)
	default:
		e.Event, e.Functions, e.Moved, e.Added, e.Set, e.Kept, e.Unsure = "patched", res.Patched, res.Moved, res.Added, res.Set, res.Kept, r.unsure(res)
	}
	return e
}

// diagnostics lists these mistakes, and those that earlier saves left.
func (r *runner) diagnostics(bad []*session.CompileError) control.Diagnostics {
	var out control.Diagnostics
	for _, ce := range append(bad, r.s.Mistakes()...) {
		out.Add(control.Diagnose(ce.Output, ce.Dir))
	}
	return out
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

func (r *runner) watching(took time.Duration, format string, args ...any) {
	r.tell(control.Event{Event: "watching", PID: int(r.s.Conn.PID), Duration: milliseconds(took), Diagnostics: r.diagnostics(nil)}, "●", format, args...)
}

func (r *runner) restarted(since time.Time, was bool) {
	more := ""
	if was {
		more = ". What it had in memory is gone"
	}
	took := time.Since(since)
	r.watching(took, "restarted · pid %d · %.1fs%s", r.s.Conn.PID, took.Seconds(), more)
	r.warn()
}

// pressed reports whether SIGQUIT ended the program because of Ctrl-\. hcc
// gets that too, maybe a moment later, and starts the program again.
func (r *runner) pressed() bool {
	if time.Since(r.quitAt) < 10*time.Second {
		return true // the program was slow to end, and the restart failed meanwhile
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

// statusWait is how long a status may take.
const statusWait = 10 * time.Second

// sessions returns the running ones, or only the one that pid belongs to: the
// program or its hcc. The error is about others that may count too.
func sessions(pid int, wait time.Duration) (found []control.Session, states []control.Status, err error) {
	type answer struct {
		i  int
		st control.Status
		error
	}
	all := control.Sessions()
	if of := with(all, pid); len(of) > 0 {
		all = of
	}
	answers, got := make(chan answer, len(all)), make([]answer, len(all))
	for i, s := range all {
		go func() {
			a := answer{i: i}
			a.st, a.error = ask(s, wait)
			answers <- a
		}()
	}
	for range all {
		a := <-answers
		if pid != 0 && a.error == nil && pid == a.st.PID {
			return all[a.i : a.i+1], []control.Status{a.st}, nil // the others may be slow to answer
		}
		got[a.i] = a
	}
	for i, a := range got {
		switch {
		case errors.Is(a.error, control.ErrGone):
		case a.error != nil:
			err = errors.Join(err, a.error)
		case pid == 0 || pid == a.st.HCC:
			found, states = append(found, all[i]), append(states, a.st)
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

// ask gets the status of one that isn't stopped, or an error.
func ask(s control.Session, wait time.Duration) (control.Status, error) {
	var st control.Status
	done := make(chan error, 1)
	go func() { done <- s.Call("status", nil, &st, wait) }()
	for {
		select {
		case err := <-done:
			return st, err
		case <-time.After(100 * time.Millisecond):
			if _, err := awake(s); err != nil {
				return control.Status{}, err
			}
		}
	}
}

// awake gives an error for an hcc that is stopped, such as with Ctrl-Z: it doesn't answer.
func awake(s control.Session) (control.Session, error) {
	for range 3 { // strace stops it for a moment
		if !session.Suspended(s.PID) {
			return s, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return control.Session{}, fmt.Errorf("hcc (pid %d) is stopped and doesn't answer; let it go on first, with fg or kill -CONT %d", s.PID, s.PID)
}

// with returns the programs of one hcc.
func with(all []control.Session, hcc int) []control.Session {
	return slices.DeleteFunc(slices.Clone(all), func(s control.Session) bool { return s.PID != hcc })
}

// chooseAny is choose for what all programs of an hcc do together.
func chooseAny(pid int) (control.Session, error) {
	all := control.Sessions()
	if pid != 0 {
		all = with(all, pid)
	}
	if len(all) > 0 && len(with(all, all[0].PID)) == len(all) {
		return awake(all[0])
	}
	return choose(pid)
}

// choose returns the one hcc that runs, or the one of pid. While that compiles
// it doesn't answer, so it is only asked who it is if that isn't clear.
func choose(pid int) (control.Session, error) {
	all := control.Sessions()
	if pid != 0 {
		all = with(all, pid)
	}
	if len(all) == 1 {
		return awake(all[0])
	}
	wait := statusWait
	if pid != 0 {
		wait = 0
	}
	found, states, err := sessions(pid, wait)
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

// pidFlag reads the arguments of a command: -pid, and the options that more
// adds.
func pidFlag(cmd string, args []string, more ...func(*flag.FlagSet)) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	pid := fs.Int("pid", 0, "")
	for _, f := range more {
		f(fs)
	}
	onlyFlags(fs, args)
	return *pid
}

func showStatus(args []string) error {
	asJSON := false
	_, states, err := sessions(pidFlag("status", args, func(fs *flag.FlagSet) { fs.BoolVar(&asJSON, "json", false, "") }), statusWait)
	for _, st := range states {
		if asJSON {
			json.NewEncoder(os.Stdout).Encode(st)
		} else {
			fmt.Print(describe(st))
		}
	}
	return err
}

func describe(st control.Status) string {
	next := whatNext(st.Paused, "the next save")
	name := ""
	if st.Name != "" {
		name = st.Name + " · "
	}
	state := map[string]string{
		"running":  "running",
		"stopped":  "stopped by a signal or a debugger; hcc goes on when the program does",
		"building": "building, then it restarts",
		"crashed":  "waiting after a crash; " + next + " goes on from there",
		"starting": "not running; hcc waits for its command to start it",
		"waiting":  "not running; " + next + " starts it",
	}[st.State]
	if st.Paused {
		state += " · " + pausedWith(len(st.Changed))
	}
	if st.Attached {
		state += ", and hcc didn't start it"
	}
	var names, unrun []string
	for _, f := range st.Patched {
		if !slices.Contains(names, f.Name) {
			names = append(names, f.Name)
		}
		if f.Unrun && !slices.Contains(unrun, f.Name) {
			unrun = append(unrun, f.Name)
		}
	}
	patched := strings.Join(names, ", ")
	if patched == "" {
		patched = "nothing"
	}
	text := fmt.Sprintf("%s\n  %s%s · %s watched\n  patched since it started: %s\n", title(st), name, state, count(st.Files, "file"), patched)
	if len(st.Deoptimized) > 0 {
		text += fmt.Sprintf("  without optimisation: %s\n", files(st.Deoptimized, 0, false))
	}
	if len(unrun) > 0 {
		text += "  not run yet: " + strings.Join(unrun, ", ") + "\n"
	}
	for i, m := range st.Memory {
		in := ""
		if i > 0 {
			in = " in " + m.In
		}
		mib := func(n uint64) float64 { return float64(n) / (1 << 20) }
		text += fmt.Sprintf("  memory for patches%s: %.1f of %.0f MiB for code, %.1f of %.0f MiB for data\n", in, mib(m.Code), mib(m.CodeSize), mib(m.Data), mib(m.DataSize))
	}
	if l := st.Last; l != nil && slices.Contains(failures, l.Event) {
		text += "  last: " + strings.ReplaceAll(l.Message, "\n", "\n        ") + "\n"
	}
	return printable(text)
}

func order(cmd string) func(args []string) error {
	return func(args []string) error {
		s, err := pick(cmd, pidFlag(cmd, args))
		if err != nil {
			return err
		}
		var res outcome
		if err := s.Call(cmd, nil, &res, 0); err != nil {
			return err
		}
		var failed error
		for _, o := range append([]outcome{res}, res.Others...) {
			who := ""
			if len(res.Others) > 0 {
				who = o.Program + ": "
			}
			if slices.Contains(failures, o.Event.Event) {
				failed = errors.Join(failed, errors.New(who+o.Message))
				continue
			}
			for _, e := range append([]control.Event{o.Event}, o.Then...) {
				fmt.Println(printable(who + e.Message))
			}
		}
		return failed
	}
}

func pick(cmd string, pid int) (control.Session, error) {
	if slices.Contains([]string{"patch", "pause", "resume"}, cmd) {
		return chooseAny(pid)
	}
	return choose(pid)
}
