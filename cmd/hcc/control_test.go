package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
			"refused [] [] [main keeps its old code, because it runs until the program ends and can't go on in the new one (a reason): build and start the program again] {[] []}"},
		{&session.Result{Patched: []string{"f()"}, Stays: "main", Why: errors.New("a reason")}, nil,
			"patched [f()] [] [] {[] []} main keeps its old code, because it runs until the program ends and can't go on in the new one (a reason): build and start the program again"},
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

// While hcc compiles, it doesn't answer.
func TestChooseBusy(t *testing.T) {
	tmp, err := os.MkdirTemp("", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	t.Setenv("TMPDIR", tmp)
	listen := func(pid int) *control.Server {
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
