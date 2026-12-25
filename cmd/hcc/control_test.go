package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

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
		{&session.Result{Patched: []string{"f()"}, Unfit: &session.Unfit{Of: 1, Optimised: []string{"/src/a.c"}, Options: []string{"-O2"}}}, nil,
			"patched [f()] [] [] {[] []} a.c is built with -O2, so the program may still use old code"},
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
