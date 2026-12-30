package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

func testTeam(names ...string) (*team, []*runner) {
	var runners []*runner
	for _, n := range names {
		runners = append(runners, &runner{args: []string{n}, life: life{alive: true}, s: &session.Session{}})
	}
	return newTeam(runners), runners
}

func TestTeamNames(t *testing.T) {
	_, rs := testTeam("build/server", "client", "./client", "x/client")
	for i, want := range []string{"server", "client", "client 2", "client 3"} {
		if rs[i].name != want {
			t.Errorf("%d is called %q, want %q", i, rs[i].name, want)
		}
	}
}

// take has some programs take part in a save. Each gets the error that its
// own patch ends with. It returns what they were told at the gate.
func take(tm *team, errs map[*runner]error) map[*runner]error {
	told, done := map[*runner]error{}, make(chan func())
	for r, err := range errs {
		go func() {
			if err == nil {
				err = tm.gate(context.Background(), r, false)
			}
			if err == nil {
				err = tm.gate(context.Background(), r, true)
			}
			res := &session.Result{Patched: []string{"f()"}}
			if err != nil {
				res = nil
			}
			tm.finish(r, &attempt{res: res, err: err})
			done <- func() { told[r] = err }
		}()
	}
	for range errs {
		(<-done)()
	}
	return told
}

func TestSaveTogether(t *testing.T) {
	tm, rs := testTeam("server", "client", "other")
	server, client, other := rs[0], rs[1], rs[2]
	now := map[string]string{"a.h": "1"}

	if tm.join(server, now, true) {
		t.Fatal("the server doesn't wait until the others have looked")
	}
	for _, r := range rs[1:] {
		if tm.idle(r, time.Now()) {
			t.Errorf("%s has something to do", r.name)
		}
	}
	if tm.join(client, now, true) {
		t.Fatal("the client doesn't wait for a look of the third program after its own")
	}
	tm.idle(other, time.Now())
	if !tm.join(client, now, true) || !tm.join(server, now, true) {
		t.Fatal("they don't start")
	}
	if tm.join(other, now, true) {
		t.Fatal("a third program joins a save that has started")
	}

	refused := &link.Restart{Reasons: []string{"no"}}
	told := take(tm, map[*runner]error{server: nil, client: refused})
	if !errors.As(told[server], new(*heldBack)) || !server.seat.waits || !client.seat.blocks {
		t.Fatalf("the server isn't held: %v", told)
	}
	for range 2 {
		for _, r := range rs {
			if tm.idle(r, time.Now()) {
				t.Errorf("%s tries again without a new save", r.name)
			}
		}
	}

	// A save of the server's alone has to wait for the client too.
	now = map[string]string{"server.c": "2"}
	tm.join(server, now, true)
	tm.idle(other, time.Now())
	if !tm.idle(client, time.Now()) {
		t.Fatal("the client isn't asked again")
	}
	tm.join(client, now, false)
	if !tm.join(server, now, true) || !tm.join(client, now, false) {
		t.Fatal("they don't start again")
	}
	if !client.s.Strict || server.s.Strict {
		t.Error("only the client may have an old mistake that counts")
	}
	if told := take(tm, map[*runner]error{server: nil, client: refused}); told[server] == nil {
		t.Fatal("the server isn't held")
	}

	client.seat.blocks = false // it was built again
	if !tm.idle(server, time.Now()) {
		t.Fatal("the server doesn't get what it waited for")
	}
	tm.join(server, now, false)
	tm.idle(client, time.Now())
	tm.idle(other, time.Now())
	if !tm.join(server, now, false) || len(tm.save.parts) > 1 {
		t.Fatal("the server has to wait for more")
	}
	if told := take(tm, map[*runner]error{server: nil}); told[server] != nil || server.seat.waits {
		t.Fatalf("the server is still held: %v", told)
	}
}

// What a program answers fits what came of the save, whether it was asked before
// that or after.
func TestAnswersOfSave(t *testing.T) {
	stamp := func() string {
		time.Sleep(3 * time.Millisecond)
		defer time.Sleep(3 * time.Millisecond)
		return control.Event{}.Stamp().Time
	}
	tm, rs := testTeam("server", "client")
	began, before := stamp(), stamp()
	for _, r := range rs {
		tm.idle(r, time.Now())
	}
	now := map[string]string{"a.c": "1"}
	tm.join(rs[0], now, true)
	tm.join(rs[1], now, true)
	take(tm, map[*runner]error{rs[0]: nil, rs[1]: nil})
	after := stamp()
	for _, c := range []struct{ event, at, began, want string }{
		{"unchanged", before, began, "patched"},
		{"refused", before, began, "patched"},
		{"unchanged", after, began, "patched"},
		{"refused", after, began, "refused"},
		{"unchanged", after, after, "unchanged"},
	} {
		answers := []outcome{{Event: control.Event{Program: "server", Event: c.event, Time: c.at}}}
		if tm.renew(answers, c.began); answers[0].Event.Event != c.want || answers[0].Program != "server" {
			t.Errorf("%+v became %+v", c, answers[0])
		}
	}
}

func TestSaveOfOneThatEnds(t *testing.T) {
	tm, rs := testTeam("server", "client")
	now := map[string]string{"a.h": "1"}
	tm.join(rs[1], now, true)
	if !tm.join(rs[0], now, true) {
		t.Fatal("they don't start")
	}
	passed := make(chan error)
	go func() { passed <- tm.gate(context.Background(), rs[0], true) }()
	select {
	case <-passed:
		t.Fatal("the server didn't wait")
	case <-time.After(50 * time.Millisecond):
	}
	tm.mu.Lock()
	tm.leave(rs[1].seat, 1)
	tm.mu.Unlock()
	if err := <-passed; err != nil {
		t.Error(err)
	}
	tm.finish(rs[0], nil)
}

// A change that had to wait doesn't go in by itself while newer ones wait for
// hcc patch.
func TestHeldWhilePaused(t *testing.T) {
	tm, rs := testTeam("server", "client")
	r := rs[0]
	file := filepath.Join(t.TempDir(), "a.c")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r.s.Inputs, r.seat.waits = []string{file}, true
	r.hold.on, r.hold.files, r.seen = true, []string{file}, map[string]string{file: "older"}
	if tm.idle(r, time.Now()) {
		t.Error("the server doesn't wait for hcc patch")
	}
	r.seen, _ = r.unsaved()
	if !tm.idle(r, time.Now()) {
		t.Error("the server doesn't get the change that had to wait")
	}
}

// It was asked to pause and to patch again, before the server was done.
func TestSaveOfOneThatLeaves(t *testing.T) {
	tm, rs := testTeam("server", "client")
	now := map[string]string{"a.h": "1"}
	tm.join(rs[1], now, true)
	if !tm.join(rs[0], now, true) {
		t.Fatal("they don't start")
	}
	tm.idle(rs[1], time.Now())
	if tm.join(rs[1], now, true) {
		t.Error("the client takes part in what it has left")
	}
	tm.finish(rs[0], nil)
	tm.join(rs[1], now, true)
	if tm.idle(rs[0], time.Now()); !tm.join(rs[1], now, true) {
		t.Error("the client can't begin another save")
	}
}

// One that has something else to do doesn't wait for the others, nor they for it.
func TestSaveOfOneThatStops(t *testing.T) {
	tm, rs := testTeam("server", "client")
	now := map[string]string{"a.h": "1"}
	tm.join(rs[1], now, true)
	if !tm.join(rs[0], now, true) || !tm.join(rs[1], now, true) {
		t.Fatal("they don't start")
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	passed := make(chan error)
	go func() { passed <- tm.gate(ctx, rs[0], false) }()
	time.Sleep(20 * time.Millisecond)
	cancel(errStopped)
	if err := <-passed; err != errStopped {
		t.Errorf("the server got %v", err)
	}
	over := make(chan bool)
	go func() { over <- tm.finish(rs[0], nil) }()
	if told := take(tm, map[*runner]error{rs[1]: nil}); told[rs[1]] != nil {
		t.Errorf("the client got %v", told[rs[1]])
	}
	<-over
}

// One that was told to end takes part in nothing more, and doesn't start again.
func TestSaveWhenOneIsToEnd(t *testing.T) {
	tm, rs := testTeam("server", "client")
	now := map[string]string{"a.h": "1"}
	tm.join(rs[1], now, true)
	if !tm.join(rs[0], now, true) {
		t.Fatal("they don't start")
	}
	over := make(chan bool)
	go func() { over <- tm.finish(rs[0], nil) }()
	r := rs[1]
	r.alive, r.ordered = false, true
	r.farewell()
	select {
	case <-over:
	case <-time.After(10 * time.Second):
		t.Error("the server waits for the client")
	}

	r.started, r.s.Done = true, make(chan error, 1)
	r.s.Done <- nil
	if err := r.stop(); err != (ended{0}) {
		t.Errorf("got %v", err)
	}
}

func TestOneBuildAtATime(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "compile_commands.json"), []byte("[]"), 0o644)
	other := filepath.Join(t.TempDir(), "link")
	os.Mkdir(other, 0o755)
	os.Symlink(filepath.Join(dir, "compile_commands.json"), filepath.Join(other, "compile_commands.json"))
	log := filepath.Join(dir, "log")
	command := "echo begin >> " + log + "; sleep 0.05; echo end >> " + log
	built := make(chan error)
	for _, db := range []string{dir, other, dir} {
		go func() {
			r := &runner{db: db, command: command, args: []string{"x"}}
			_, err := r.build(false)
			b, _ := os.ReadFile(log)
			time.Sleep(50 * time.Millisecond)
			after, _ := os.ReadFile(log)
			if err == nil && string(b) != string(after) {
				err = errors.New("another build started before this one was read")
			}
			r.unlock()
			built <- err
		}()
	}
	for range 3 {
		if err := <-built; err != nil {
			t.Error(err)
		}
	}
	if b, _ := os.ReadFile(log); string(b) != strings.Repeat("begin\nend\n", 3) {
		t.Errorf("builds overlap: %q", b)
	}
}

// toldOf returns what the user reads when a save ends like this.
func toldOf(t *testing.T, outs map[*runner]*attempt, files ...string) string {
	t.Helper()
	was := messages
	defer func() { messages = was }()
	var b strings.Builder
	messages = &b
	saved := map[string]bool{}
	for _, f := range files {
		saved[f] = true
	}
	var parts []*part
	for r, out := range outs {
		if out.changed == nil {
			out.changed = saved
		}
		r.seat.files = saved
		parts = append(parts, &part{seat: r.seat, out: out})
	}
	slices.SortFunc(parts, func(a, b *part) int { return strings.Compare(a.r.name, b.r.name) })
	tell(parts)
	return b.String()
}

// A program looks again at a save that another file came with. A mistake that
// was told isn't told again.
func TestMistakeToldOnce(t *testing.T) {
	_, rs := testTeam("client", "server")
	mistake := func() error {
		return &session.CompileError{Output: "a.c:1:1: error: no", Dir: "/"}
	}
	outs := map[*runner]*attempt{rs[0]: {err: mistake()}, rs[1]: {err: mistake()}}
	if s := toldOf(t, outs, "/a.c"); strings.Count(s, "a.c:1:1") != 1 {
		t.Errorf("the first time: %q", s)
	}
	held := &heldBack{by: []string{"client"}}
	for _, out := range outs {
		out.repeated, out.changed = true, map[string]bool{}
	}
	if s := toldOf(t, outs); s != "" {
		t.Errorf("the second time: %q", s)
	}
	outs[rs[1]] = &attempt{err: held, repeated: true, changed: map[string]bool{}}
	if s := toldOf(t, outs); s != "" {
		t.Errorf("held back a second time: %q", s)
	}
	outs[rs[1]] = &attempt{err: held}
	if s := toldOf(t, outs, "/b.c"); !strings.Contains(s, "server: ") || strings.Contains(s, "a.c:1:1") {
		t.Errorf("a save of the server's: %q", s)
	}
}

func TestNotLoadedAnywhere(t *testing.T) {
	_, rs := testTeam("client", "server")
	away := func(files ...string) *attempt { return &attempt{res: &session.Result{Away: files}} }
	for _, c := range []struct {
		client, server []string
		told           bool
	}{
		{[]string{"/a.c"}, nil, false},
		{[]string{"/a.c"}, []string{"/a.c"}, true},
	} {
		outs := map[*runner]*attempt{rs[0]: away(c.client...), rs[1]: away(c.server...)}
		if s := toldOf(t, outs, "/a.c"); strings.Contains(s, "not in the running program") != c.told {
			t.Errorf("%v and %v: %q", c.client, c.server, s)
		}
	}
}

// The clock for the times of files is a bit behind, so a file that was saved right
// after a build can look older than its end.
func TestFixRightAfterFailedBuild(t *testing.T) {
	tm, rs := testTeam("server", "client")
	r, file := rs[0], filepath.Join(t.TempDir(), "client.c")
	write := func(text string, at time.Time) {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(file, at, at)
	}
	now := time.Now()
	write("mistake", now.Add(-time.Second))
	failed := &making{began: now.Add(-time.Minute), ended: now, err: errors.New("exit status 1")}
	tm.built, r.stuck = failed, &stuck{failed, stamps([]string{file})}
	if r.loose() {
		t.Error("another build before the fix")
	}
	write("the fix", now.Add(-2*time.Millisecond))
	if !r.loose() {
		t.Error("no other build after the fix")
	}
	tm.built = &making{began: now, ended: now.Add(time.Minute), err: errors.New("exit status 1")}
	if r.loose() {
		t.Error("another build for what a later one failed with")
	}
}
