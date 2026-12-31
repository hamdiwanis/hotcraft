package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

func TestOutcome(t *testing.T) {
	r := &runner{}
	changed := map[string]bool{"/src/b.h": true, "/src/a.c": true}
	shared := "/src/b.h:1:2: error: expected ';'"
	for _, c := range []struct {
		res  *session.Result
		err  error
		want string
	}{
		{&session.Result{Patched: []string{"f()"}, Kept: []string{"n"}}, nil, "patched [f()] [n] [] {[] []}"},
		{&session.Result{Kept: []string{"n"}}, nil, "unchanged [] [n] [] {[] []}"},
		{&session.Result{Stays: "main", Why: errors.New("a reason")}, nil,
			"refused [] [] [main keeps its old code, because it runs until the program ends and can't go on in the new one (a reason); a restart is needed: type hcc restart] {[] []}"},
		{&session.Result{Patched: []string{"f()"}, Stays: "main", Why: errors.New("a reason")}, nil,
			"patched [f()] [] [] {[] []} main keeps its old code, because it runs until the program ends and can't go on in the new one (a reason); a restart is needed: type hcc restart"},
		{&session.Result{Stays: "main", Why: &session.Debugger{Why: "a breakpoint"}}, nil, "refused [] [] [main keeps its old code for now: a breakpoint] {[] []}"},
		{&session.Result{Moved: []string{"main"}}, nil, "patched [main] [] [] {[] []}"},
		{nil, &link.Restart{Reasons: []string{"one", "two"}}, "refused [] [] [one two] {[] []}"},
		{nil, errors.New("no memory"), "refused [] [] [no memory] {[] []}"},
		{nil, errors.Join(&session.CompileError{Output: shared}, &session.CompileError{Output: shared + "\n/src/a.c:3: error: no"}), "compile_error [] [] [] {[{/src/b.h 1 2 expected ';' []} {/src/a.c 3 0 no []}] []}"},
	} {
		e := r.outcome(c.res, c.err, changed, 5*time.Millisecond)
		got := strings.TrimSpace(fmt.Sprintf("%s %v %v %v %v %s", e.Event, e.Functions, e.Kept, e.Reasons, e.Diagnostics, e.Unsure))
		if got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
		if strings.Join(e.Files, " ") != "/src/a.c /src/b.h" || e.Duration != 5 {
			t.Errorf("%+v", e)
		}
	}
}

// hcc attach answers before it is connected to the program, which runs.
func TestStatusAttaching(t *testing.T) {
	tmp, err := os.MkdirTemp("", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	dir := filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-x", os.Getpid()))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := &runner{pid: 4711, exe: "app", args: []string{"app"}, s: &session.Session{}}
	if r.control, err = control.Listen(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.control.Close)
	go func() {
		for c := range r.control.Calls() {
			c.Answer(r.status(c.Request, r.facts()))
		}
	}()
	_, states, err := sessions(0, 5*time.Second)
	if err != nil || len(states) != 1 || states[0].PID != 4711 || states[0].State != "running" {
		t.Errorf("%+v %v", states, err)
	}
}

// sockets returns a function that opens the socket of an hcc with this pid. There are no others.
func sockets(t *testing.T) func(pid int) *control.Server {
	t.Helper()
	tmp, err := os.MkdirTemp("", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	return func(pid int) *control.Server {
		dir := filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-x", pid))
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		s, err := control.Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
}

// An hcc that is stuck doesn't answer.
func TestChooseBusy(t *testing.T) {
	listen := sockets(t)
	busy, other := os.Getpid(), os.Getppid()
	is := func(pid, want int) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			if s, err := choose(pid); err != nil || s.PID != want {
				t.Errorf("choose(%d): %v %v, want %d", pid, s.PID, err, want)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("choose(%d) waits for hcc", pid)
		}
	}
	listen(busy)
	is(0, busy)
	is(busy, busy)
	s := listen(other)
	go func() {
		for c := range s.Calls() {
			c.Answer(control.Status{HCC: other, PID: 4711}, nil)
		}
	}()
	is(busy, busy)
	is(4711, other)
}

// An hcc that was stopped with Ctrl-Z never answers. It may have the program that is asked for.
func TestChooseStopped(t *testing.T) {
	listen := sockets(t)
	cmd := exec.Command("sleep", "1000")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	other, asleep := os.Getpid(), cmd.Process.Pid
	cmd.Process.Signal(syscall.SIGSTOP)
	for end := time.Now().Add(5 * time.Second); !session.Suspended(asleep); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it didn't stop")
		}
	}
	is := func(choose func(int) (control.Session, error), pid, want int) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			s, err := choose(pid)
			if want != 0 && (err != nil || s.PID != want) {
				t.Errorf("%d: %v %v, want %d", pid, s.PID, err, want)
			} else if want == 0 && (err == nil || !strings.Contains(err.Error(), fmt.Sprintf("hcc (pid %d) is stopped", asleep))) {
				t.Errorf("%d: %v %v", pid, s.PID, err)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%d: it waits", pid)
		}
	}
	listen(asleep)
	is(choose, 0, 0)
	is(chooseAny, 0, 0)
	s := listen(other)
	go func() {
		for c := range s.Calls() {
			time.Sleep(time.Second) // as during a compile
			c.Answer(control.Status{HCC: other, PID: 4711}, nil)
		}
	}()
	for _, f := range []func(int) (control.Session, error){choose, chooseAny} {
		is(f, asleep, 0)
		is(f, 4711, other)
		is(f, 4712, 0)
		is(f, other, other)
	}
	if found, _, err := sessions(0, statusWait); len(found) != 1 || found[0].PID != other || err == nil {
		t.Errorf("found %v, %v", found, err)
	}
}

// Whichever hcc comes first in the list, its programs can be asked together.
func TestChooseAny(t *testing.T) {
	tmp, err := os.MkdirTemp("", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	run := func(pid int, programs ...int) {
		for _, p := range programs {
			dir := filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-%d", pid, p))
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			s, err := control.Listen(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Close)
			go func() {
				for c := range s.Calls() {
					c.Answer(control.Status{HCC: pid, PID: p}, nil)
				}
			}()
		}
	}
	is := func(pid, want int) {
		t.Helper()
		if s, err := chooseAny(pid); err != nil || s.PID != want {
			t.Errorf("chooseAny(%d): %v %v, want %d", pid, s.PID, err, want)
		}
	}
	one, two := os.Getpid(), os.Getppid()
	run(one, 4711, 4712)
	is(0, one)
	run(two, 4713, 4714)
	is(one, one)
	is(two, two)
	is(4712, one)
	is(4713, two)
	if s, err := chooseAny(0); err == nil {
		t.Errorf("chose %d of two", s.PID)
	}
}

func TestOneFile(t *testing.T) {
	for n, want := range map[int]string{1: "running · 1 file watched\n", 2: "running · 2 files watched\n"} {
		if got := describe(control.Status{State: "running", Files: n}); !strings.Contains(got, want) {
			t.Errorf("want %q: %s", want, got)
		}
	}
	if one, two := steady(1), steady(2); one != "the one function that runs all the time" || two != "the 2 functions that run all the time" {
		t.Error(one, two)
	}
}

// A build is only advised where hcc can't restart the program.
func TestAnew(t *testing.T) {
	const press, call = `a restart is needed: press Ctrl-\ or type hcc restart`, "a restart is needed: type hcc restart"
	here := &runner{tty: &terminal{}}
	for _, c := range []struct {
		r    *runner
		want string
	}{
		{here, press},
		{&runner{tty: &terminal{}, command: "make", hold: hold{on: true}}, press},
		{&runner{}, call},
		{&runner{first: here}, press},
		{&runner{first: &runner{}}, call},
		{&runner{pid: 42}, "a restart is needed: build and start the program again"},
	} {
		cmp.Or(c.r.first, c.r).args = []string{""}
		if got := c.r.anew(); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
		if got := c.r.advice(&link.Restart{Reasons: []string{"the layout of A changed"}}); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
		if c.r.first == nil && c.r.pid == 0 && c.r.command == "" {
			script := *c.r
			script.exe = "app"
			want := strings.Replace(c.want, ": ", ": build the program, then ", 1)
			if got := script.advice(&link.Restart{Reasons: []string{"the layout of A changed"}}); got != want {
				t.Errorf("a script: %q, want %q", got, want)
			}
		}
		for _, re := range []*link.Restart{{Missing: []string{"f"}}, {Broken: true}} {
			if got := c.r.advice(re); got != "and a restart doesn't help. The change goes live once this is solved:" {
				t.Errorf("%+v: %s", re, got)
			}
			if c.r.suggest(re); c.r.advised {
				t.Errorf("%+v: advice that doesn't help", re)
			}
		}
	}
}
