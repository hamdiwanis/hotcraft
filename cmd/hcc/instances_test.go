package main

import (
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

func TestInstancesFull(t *testing.T) {
	r := &runner{more: &instances{}}
	want := func(why string) {
		t.Helper()
		if got := r.full(); (got == "") != (why == "") || !strings.Contains(got, why) {
			t.Errorf("got %q, want %q", got, why)
		}
	}
	want("")
	r.more.running.Store(mostInstances - 1)
	want("")
	r.more.running.Store(mostInstances)
	want("only 9")
	r.more = nil
	want("")
	r.settings.Generate = "make headers"
	want("generate_from")
	r.settings.GenerateFrom = []string{"*.proto"}
	want("")
}

func TestInstancesInTeam(t *testing.T) {
	tm, rs := testTeam("server", "client")
	guest := func() *runner {
		r := &runner{first: rs[1], exe: "client", s: &session.Session{}}
		tm.add(r)
		return r
	}
	second, third := guest(), guest()
	if second.name != "client 2" || third.name != "client 3" {
		t.Errorf("they are called %q and %q", second.name, third.name)
	}
	tm.dismiss(second)
	if again := guest(); again.name != "client 2" || len(tm.seats) != 4 {
		t.Errorf("%q comes after client 2, and there are %d", again.name, len(tm.seats))
	}
	if !tm.leads(rs[0]) || tm.leads(rs[1]) {
		t.Error("the first one doesn't lead")
	}
	tm.dismiss(rs[0])
	if tm.leads(rs[0]) || !tm.leads(rs[1]) || tm.leads(third) {
		t.Error("the second one doesn't lead after the first one has ended")
	}
}
