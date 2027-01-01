package e2e

import (
	"strings"
	"syscall"
	"testing"
	"time"
)

func (a *app) see(key, value string) (st state) {
	a.t.Helper()
	a.poll(key+"="+value, func() bool {
		st = a.next()
		return st[key] == value
	})
	return st
}

// loops waits for a restart that hotcraft decides on some time after a save.
func (a *app) loops(from int, was state, name string) state {
	a.t.Helper()
	a.waitLogFrom(from, "a restart is needed")
	a.waitLogFrom(from, "it keeps its old code because it doesn't return: "+name)
	a.waitLogFrom(from, "● restarted")
	now := a.next()
	if now["pid"] == was["pid"] {
		a.t.Errorf("still the old process: %v", now)
	}
	return now
}

// A function that never returns, and whose loop can't go on in the new code,
// gets it with a restart.
func TestLoop(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "loops")
	first := a.see("runs", "1")
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", "running = 1;", "running = 2;"), "run()")
	time.Sleep(500 * time.Millisecond)
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "runs", "1", "pid", first["pid"])
	second := a.loops(from, first, "run()")
	a.want(a.see("runs", "2"), "label", "v2", "pid", second["pid"])
	if n := a.snapshot(&a.notes); len(n) != 1 || !strings.Contains(n[0], "old code: run() (") {
		t.Errorf("want one hint about run(): %q", n)
	}

	// It waits all the time, but nothing will call it again.
	from = len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", "working = 1;", "working = 2;"), "worker()")
	a.loops(from, second, "worker()")
	a.see("works", "2")
}

// A failed build isn't the end of it.
func TestLoopFailedBuild(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "loops")
	first := a.see("runs", "1")
	a.touch("broken")
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", "running = 1;", "running = 2;"), "run()")
	a.waitLogFrom(from, "the build failed (exit status 3); the program goes on with its old code")
	n := len(a.snapshot(&a.log))
	time.Sleep(5 * time.Second)
	if more := a.snapshot(&a.log)[n:]; len(more) > 1 { // the build's own message
		t.Errorf("built again without a save: %q", more)
	}
	a.want(a.next(), "pid", first["pid"], "runs", "1")
	a.sh("rm", "broken")
	from = len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.loops(from, first, "run()")
	a.want(a.see("runs", "2"), "label", "v2")
}

// The program must not lose its state for calls that end, or that call the new
// code themselves.
func TestNoLoop(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "loops")
	first := a.see("runs", "1")
	a.see("asks", "1")
	a.patched(a.edit("main.cpp", "slows = 1;", "slows = 2;"), "slow()")
	a.patched(a.edit("main.cpp", "asks = 1;", "asks = 2;"), "ask()")
	a.patched(a.edit("main.cpp", "dives = 1;", "dives = 2;"), "dive(int)")
	a.patched(a.edit("main.cpp", "running = 1;", "running = 2;"), "run()")
	a.patched(a.edit("main.cpp", "running = 2;", "running = 1;"), "run()")
	time.Sleep(7 * time.Second)
	a.see("slows", "2") // after 200 naps, which are longer on a busy machine
	a.want(a.next(), "pid", first["pid"], "runs", "1", "asks", "1", "slows", "2", "dives", "2")
	hints := strings.Join(a.snapshot(&a.notes), "\n")
	if !strings.Contains(hints, "ask()") || strings.Contains(hints, "run()") {
		t.Errorf("want a hint about ask() and none about run(): %s", hints)
	}
	syscall.Kill(first.num("pid"), syscall.SIGUSR1)
	a.see("asks", "2")
	time.Sleep(4 * time.Second)
	a.want(a.next(), "pid", first["pid"])
}

// main is certain to go on, so there is nothing to wait for.
func TestMainLoop(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "startup")
	a.moves("main.cpp", `"tick=%d word`, `"tock=%d word`)
	time.Sleep(5 * time.Second)
	if st := a.next(); st["tock"] == "" {
		t.Errorf("still the old loop: %v", st)
	}
	from := len(a.snapshot(&a.log))
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restart") {
		t.Errorf("no restart was needed: %s", log)
	}
	said := a.edit("main.cpp", "int tick = 1;", "int tick = 1000000;")
	if !strings.Contains(said, "not patched, a restart is needed") || !strings.Contains(said, "main runs until the program ends") {
		t.Errorf("no restart: %s", said)
	}
	a.waitLogFrom(from, "● restarted")
	if st := a.next(); st.num("tock") < 1000000 {
		t.Errorf("still the old loop: %v", st)
	}
}

// It looked like a loop, but returns before the new build is ready.
func TestLoopReturns(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "loops")
	first := a.see("stays", "1")
	a.touch("slow")
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", "stays = 1;", "stays = 2;"), "stay()")
	a.waitLogFrom(from, "building")
	syscall.Kill(first.num("pid"), syscall.SIGUSR2)
	a.waitLogFrom(from, "no restart: the old code returned in the meantime")
	a.want(a.see("stays", "2"), "pid", first["pid"])
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "pid", first["pid"])
}
