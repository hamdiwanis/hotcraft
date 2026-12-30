package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type program struct {
	name      string
	repo, tag string
	commit    string
	build     string // a command line
	recorded  bool   // the build doesn't write compile_commands.json
	db        string // its folder, if not the top one
	exe       string
	args      func(r *run) []string
	env       []string
	before    func(r *run) error                        // the build: puts what the program needs next to it
	setup     func(r *run) error                        // gives the program a state
	probe     func(r *run, what string) (string, error) // asks the program
	state     func(r *run) error                        // fails if the state is gone
	edits     []edit
}

type kind string

// Edits that change what functions do, directly or through what they use.
const (
	body     kind = "function"
	static   kind = "static function"
	text     kind = "text"
	switches kind = "switch case"
	header   kind = "header"
	macro    kind = "macro"
	table    kind = "constant table"
	added    kind = "new function"
	variable kind = "new static"
	loop     kind = "endless loop"
)

// Edits that can't be patched into a running program.
const (
	layout  kind = "struct field"
	startup kind = "startup"
	initial kind = "initial value"
)

func (k kind) function() bool { return k != layout && k != startup && k != initial }

// An edit replaces old by new in a file. What the program answers to probe
// has to match want afterwards, and not before. "trace" asks for what the edited
// code wrote to the file $TRACE since the save, and "output" for what the
// program printed.
type edit struct {
	name  string
	kind  kind
	file  string
	old   string
	new   string
	also  []change // in the same save
	probe string
	was   string // in the answer before, if that says more
	want  string // a regular expression
}

type change struct{ file, old, new string }

func (e *edit) changes() []change { return append([]change{{e.file, e.old, e.new}}, e.also...) }

type verdict string

const (
	live    verdict = "live"
	refused verdict = "refused"
	missed  verdict = "no effect" // and hcc said so
	wrong   verdict = "WRONG"     // hcc said "patched", or the program was damaged
)

type outcome struct {
	edit  *edit
	is    verdict
	says  string        // hcc's reason, or what went wrong
	took  time.Duration // from the save to hcc's answer
	patch string        // the functions hcc named
}

// run is a program running under hcc.
type run struct {
	*tool
	p     *program
	dir   string
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *output
	log   string
	pid   int
	since time.Time // that it runs
	ready time.Duration
	ended chan struct{}
	trace string
	notes map[string]string // of the program's own functions
}

type output struct {
	mu sync.Mutex
	b  []byte
}

func (o *output) Write(b []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.b = append(o.b, b...)
	return len(b), nil
}

func (o *output) from(at int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.b[min(at, len(o.b)):])
}

func (o *output) size() int { return len(o.from(0)) }

// poll waits until f returns true.
func poll(limit time.Duration, f func() bool) bool {
	for end := time.Now().Add(limit); ; time.Sleep(5 * time.Millisecond) {
		if f() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// try builds a program, runs it and does all its edits.
func (t *tool) try(p *program) (*result, error) {
	res := &result{program: p}
	r := &run{tool: t, p: p, dir: filepath.Join(t.dir, p.name+"-"+t.cc), notes: map[string]string{}}
	t0 := time.Now()
	if err := t.fetch(p, r.dir); err != nil {
		return nil, err
	}
	defer r.stop()
	if err := r.start(); err != nil {
		return nil, err
	}
	res.ready = r.ready
	t.say("%s: built and started in %.0fs", p.name, time.Since(t0).Seconds())
	for i := range p.edits {
		e := &p.edits[i]
		if len(t.only) > 0 && !containsAny(e.name, t.only) {
			continue
		}
		o, err := r.edit(e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.name, err)
		}
		res.outcomes = append(res.outcomes, o)
		t.say("  %-9s %-15s %s · %dms %s", o.is, e.kind, e.name, o.took.Milliseconds(), o.says)
		if o.is == wrong {
			r.stop()
			if err := r.start(); err != nil {
				return nil, err
			}
		}
	}
	if t.now {
		return res, r.learned()
	}
	return res, nil
}

func (t *tool) say(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }

func containsAny(s string, parts []string) bool {
	for _, p := range parts {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func (r *run) start() error {
	if err := r.before(); err != nil {
		return err
	}
	db, err := filepath.Join(r.dir, r.p.db), error(nil)
	if r.p.recorded {
		db, err = r.record()
	} else {
		err = r.sh(r.dir, r.p.build)
	}
	if err != nil {
		return err
	}
	r.log, r.trace = filepath.Join(r.dir, "hcc.log"), filepath.Join(r.dir, "trace.txt")
	os.Remove(r.log)
	if err := os.WriteFile(r.trace, nil, 0o644); err != nil {
		return err
	}
	args := []string{"run", "-v", "-log", r.log, "-p", db, "--", filepath.Join(r.dir, r.p.exe)}
	r.cmd = exec.Command(r.hcc, append(args, r.p.args(r)...)...)
	r.cmd.Dir = r.dir
	r.cmd.Env = append(append(os.Environ(), "TRACE="+r.trace), r.p.env...)
	r.out = &output{}
	r.cmd.Stdout, r.cmd.Stderr = r.out, r.out
	r.cmd.WaitDelay = 5 * time.Second // the program can outlive hcc, and has these too
	if r.in, err = r.cmd.StdinPipe(); err != nil {
		return err
	}
	if err := r.cmd.Start(); err != nil {
		return err
	}
	r.ended = make(chan struct{})
	go func() { r.cmd.Wait(); close(r.ended) }()
	watching := regexp.MustCompile(`watching \d+ files? · pid (\d+)`)
	var at []string
	if poll(20*time.Minute, func() bool {
		at = watching.FindStringSubmatch(r.said(0))
		return at != nil || r.over()
	}); at == nil {
		return fmt.Errorf("hcc didn't start it: %s\n%s", r.said(0), last(r.out.from(0), 2000))
	}
	r.pid, _ = strconv.Atoi(at[1])
	r.since = time.Now()
	if r.p.setup != nil {
		if err := r.p.setup(r); err != nil {
			return fmt.Errorf("setup: %w\n%s", err, last(r.out.from(0), 2000))
		}
	}
	if !r.now {
		if err := r.learned(); err != nil {
			return err
		}
		r.ready = time.Since(r.since)
		r.say("%s: hcc had compiled every file once after %.0fs", r.p.name, r.ready.Seconds())
	}
	return r.p.state(r)
}

const patience = 3 * time.Hour

// learned waits until hcc has compiled every file. Then it also knows whether
// the patches before that were right.
func (r *run) learned() error {
	const early = "was patched before hcc knew the rest of the program, and that was wrong"
	var said string
	ready := false
	poll(patience, func() bool {
		said = r.said(0)
		ready = strings.Contains(said, "compiled every file once:")
		return ready || r.over() || strings.Contains(said, early) || !r.now && strings.Contains(said, "hcc ✗")
	})
	if i := strings.Index(said, early); i >= 0 {
		return fmt.Errorf("a wrong patch: %s", said[strings.LastIndex(said[:i], "\n")+1:])
	}
	if !ready {
		return fmt.Errorf("hcc didn't compile every file: %s", last(said, 2000))
	}
	return nil
}

func (r *run) over() bool {
	select {
	case <-r.ended:
		return true
	default:
		return false
	}
}

func (r *run) stop() {
	if r.cmd == nil || r.cmd.Process == nil {
		return
	}
	if !r.over() {
		r.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-r.ended:
		case <-time.After(5 * time.Second):
			syscall.Kill(r.pid, syscall.SIGKILL)
			<-r.ended
		}
	} else if !r.cmd.ProcessState.Exited() && r.pid != 0 {
		syscall.Kill(r.pid, syscall.SIGKILL)
	}
	r.in.Close()
}

func last(s string, n int) string { return s[max(0, len(s)-n):] }

// said returns hcc's messages after the first at bytes.
func (r *run) said(at int) string {
	b, _ := os.ReadFile(r.log)
	return string(b[min(at, len(b)):])
}

// answer is hcc's last word on a save.
var answer = regexp.MustCompile(`(?m)^hcc (✓ patched .*|↻ .*|✗ .*|· no function changed.*)\n`)

// told is what hcc says after a patch about what it didn't change.
var told = regexp.MustCompile(`(kept the current value of|still running its old code|still using the old).*`)

// unrun reports whether hcc said that all functions of a patch haven't run
// since. If one did, the others don't explain why nothing changed.
func unrun(says string) bool {
	_, names, _ := strings.Cut(says, "hcc ✓ patched ")
	names, _, _ = strings.Cut(names, " · ")
	names, _, _ = strings.Cut(names, ", and moved ")
	_, idle, ok := strings.Cut(says, "hcc · not run since the patch: ")
	idle, _, _ = strings.Cut(idle, ". If it only runs at startup")
	if !ok || names == "" {
		return false
	}
	for _, n := range strings.Split(names, ", ") {
		if !strings.Contains(", "+idle+", ", ", "+n+", ") {
			return false
		}
	}
	return true
}

func (r *run) save(changes []change, back bool) (says string, took time.Duration, err error) {
	at := len(r.said(0))
	t0 := time.Now()
	for _, c := range changes {
		if err := keep(r.dir, c.file); err != nil {
			return "", 0, err
		}
		path := filepath.Join(r.dir, c.file)
		b, err := os.ReadFile(path)
		if err != nil {
			return "", 0, err
		}
		from, to := c.old, c.new
		if back {
			from, to = to, from
		}
		if n := strings.Count(string(b), from); n != 1 {
			return "", 0, fmt.Errorf("%s has the text %d times: %s", c.file, n, from)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(string(b), from, to, 1)), 0o644); err != nil {
			return "", 0, err
		}
	}
	limit := 5 * time.Minute
	if r.now {
		limit = patience // it may wait for the files that hcc hasn't compiled yet
	}
	if !poll(limit, func() bool { return answer.MatchString(r.said(at)) || r.over() }) {
		return "", 0, errors.New("hcc didn't answer")
	}
	took = time.Since(t0)
	time.Sleep(20 * time.Millisecond) // the lines after the first
	return strings.TrimSpace(r.said(at)), took, nil
}

func (r *run) edit(e *edit) (*outcome, error) {
	o := &outcome{edit: e}
	at := len(r.said(0))
	want := regexp.MustCompile(e.want)
	from := r.traced()
	ask := func() (string, error) {
		switch e.probe {
		case "trace":
			b, err := os.ReadFile(r.trace)
			return string(b[min(from, len(b)):]), err
		case "output":
			return r.out.from(from), nil
		}
		return r.p.probe(r, e.probe)
	}
	got, err := ask()
	if err != nil {
		return nil, err
	}
	if e.was != "" && !strings.Contains(got, e.was) || want.MatchString(got) {
		return nil, fmt.Errorf("before the edit, %q answers %q", e.probe, got)
	}
	from = r.traced()
	if e.probe == "output" {
		from = r.out.size()
	}
	says, took, err := r.save(e.changes(), false)
	if err != nil {
		return nil, err
	}
	o.took, o.says = took, reason(says)
	if r.verbose {
		r.say("%s", says)
	}
	patched := strings.Contains(says, "hcc ✓ patched")
	if patched {
		o.says, o.patch = "", reason(says)
	}
	limit := 3 * time.Second
	if !patched {
		limit = 300 * time.Millisecond
	}
	ok := poll(limit, func() bool {
		got, err = ask()
		return err == nil && want.MatchString(got)
	})
	if r.verbose {
		r.say("    %s → %s", e.probe, last(got, 300))
	}
	switch {
	case patched && ok:
		o.is = live
	case patched && told.MatchString(r.said(at)):
		o.is, o.says = refused, told.FindString(r.said(at))
	case patched && poll(3*time.Second, func() bool { return unrun(r.said(at)) }):
		o.is, o.says = missed, "patched, and hcc said that it hasn't run since"
	case patched:
		o.is, o.says = wrong, fmt.Sprintf("%q answers %q", e.probe, last(got, 200))
	case ok:
		o.is, o.says = wrong, "it has an effect, but hcc said: "+o.says
	case strings.Contains(says, "hcc · no function changed") && !told.MatchString(says):
		o.is, o.says = missed, "no function changed"
	default:
		o.is = refused
	}
	if err := r.healthy(); err != nil {
		o.is, o.says = wrong, err.Error()
		return o, nil
	}
	if o.is == refused || o.is == missed {
		if says, _, err = r.save(e.changes(), true); err != nil {
			return nil, err
		}
		if stuck(r.said(0)[:at], says) {
			o.is, o.says = wrong, "taking it back: "+reason(says)
		}
		if err := r.healthy(); err != nil {
			o.is, o.says = wrong, err.Error()
		}
	}
	return o, nil
}

// stuck reports whether hcc refuses a file that is as it was before the edit.
// It repeats what it said about an earlier edit.
func stuck(before, says string) bool {
	return (strings.Contains(says, "✗") || strings.Contains(says, "↻")) && !strings.Contains(before, reason(says))
}

func (r *run) traced() int {
	b, _ := os.ReadFile(r.trace)
	return len(b)
}

// healthy fails if the program ended or lost its state.
func (r *run) healthy() error {
	if r.over() {
		return fmt.Errorf("the program ended, or hcc: %v: %s", r.cmd.ProcessState, last(r.said(0), 300))
	}
	if err := syscall.Kill(r.pid, 0); err != nil {
		return fmt.Errorf("process %d is gone", r.pid)
	}
	if err := r.p.state(r); err != nil {
		return fmt.Errorf("the state is gone: %w", err)
	}
	return nil
}

var skip = regexp.MustCompile(`^hcc \$ |^hcc · (waited|hcc restarts the program itself|saves of)|not patched, (a restart is needed|and a restart doesn't help)|no function changed`)

// reason is what hcc said, in one line and without the timings.
func reason(says string) string {
	var out []string
	for _, l := range strings.Split(says, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || skip.MatchString(l) {
			continue
		}
		l = strings.TrimPrefix(l, "hcc ")
		out = append(out, strings.TrimPrefix(strings.TrimPrefix(l, "· "), "↻ "))
	}
	if n := len(out); n > 4 {
		out = append(out[:3], fmt.Sprintf("and %d more", n-3))
	}
	return strings.Join(out, "; ")
}
