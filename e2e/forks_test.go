package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// from returns the next line that a process of the program prints.
func (a *app) from(name string) (st state) {
	a.t.Helper()
	from := time.Now().UnixMilli()
	a.poll(name+" to print", func() bool {
		out := a.snapshot(&a.out)
		for i := len(out) - 1; i >= 0 && i > len(out)-200; i-- {
			if st = parse(out[i]); st["name"] == name && st.num("t") > int(from) {
				return true
			}
		}
		return false
	})
	return st
}

// of returns the next line that the process pid prints.
func (a *app) of(pid string) (st state) {
	a.t.Helper()
	n := len(a.snapshot(&a.out))
	a.poll("process "+pid+" to print", func() bool {
		for _, l := range a.snapshot(&a.out)[n:] {
			if s := parse(l); s["pid"] == pid {
				st = s
			}
		}
		return st != nil
	})
	return st
}

func (a *app) pids() (pids []int) {
	for _, l := range a.snapshot(&a.out) {
		if pid := parse(l).num("pid"); pid > 0 && !slices.Contains(pids, pid) {
			pids = append(pids, pid)
		}
	}
	return pids
}

func startForks(t *testing.T, mode string, env ...string) *app {
	t.Helper()
	a := build(t, "forks")
	a.env = env
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, mode)
	return a
}

func testForkedWorkers(t *testing.T, env ...string) {
	t.Parallel()
	a := startForks(t, "workers", env...)
	names := []string{"main", "one", "two", "outer", "inner"}
	before := map[string]state{}
	for _, n := range names {
		before[n] = a.from(n)
		a.want(before[n], "left", "1", "thrown", "1")
	}
	check := func(said string, others int, pairs ...string) {
		t.Helper()
		if !strings.Contains(said, fmt.Sprintf("also in %d processes it forked", others)) || strings.Contains(said, "old code") {
			t.Errorf("want %d more processes: %s", others, said)
		}
		for _, n := range names {
			st := a.from(n)
			a.want(st, append(pairs, "pid", before[n]["pid"])...)
			if st.num("n") <= before[n].num("n") {
				t.Errorf("%s lost its state: %v, then %v", n, before[n], st)
			}
			before[n] = st
		}
	}
	said := a.edit("work.cpp", "int left() { return 1; }", "int left() { return 2; }", "int right() { return 1; }", "int right() { return 2; }")
	a.patched(said, "left()", "right()")
	check(said, 4, "left", "2", "right", "2")

	// Exceptions, and a new variable that each process has for itself.
	said = a.edit("work.cpp", "if (x > 0) throw x;", "static int calls = 100;\n\tif (x > 0) throw x + calls++;")
	a.patched(said, "check(int)")
	check(said, 4, "left", "2")
	own := func(n string) {
		t.Helper()
		st, next := a.from(n), a.from(n)
		if st.num("thrown") < 101 || next.num("thrown")-st.num("thrown") != next.num("n")-st.num("n") {
			t.Errorf("%s doesn't count its own calls: %v, then %v", n, st, next)
		}
	}
	for _, n := range names {
		own(n)
	}

	// One that was forked from patched code.
	syscall.Kill(before["main"].num("pid"), syscall.SIGUSR1)
	names = append(names, "late")
	before["late"] = a.from("late")
	a.want(before["late"], "left", "2")
	own("late")
	said = a.edit("work.cpp", "int left() { return 2; }", "int left() { return 3; }")
	a.patched(said, "left()")
	check(said, 5, "left", "3", "right", "2")
	own("late")
	own("inner")

	syscall.Kill(before["two"].num("pid"), syscall.SIGKILL)
	names = slices.DeleteFunc(names, func(n string) bool { return n == "two" })
	said = a.edit("work.cpp", "int right() { return 2; }", "int right() { return 3; }")
	a.patched(said, "right()")
	check(said, 4, "left", "3", "right", "3")
}

func TestForkedWorkers(t *testing.T) { testForkedWorkers(t) }

// Each patch needs more memory than the program had when it forked.
func TestForkedWorkersRooms(t *testing.T) { testForkedWorkers(t, "HOTCRAFT_POOL=0") }

// The program and its forks go on without their main threads.
func TestForkedWorkersEnded(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux keeps an ended main thread")
	}
	testForkedWorkers(t, "ENDED=1")
}

func TestForkedWorkersSignals(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("macOS suspends threads directly")
	}
	testForkedWorkers(t, "HOTCRAFT_PAUSE=signals")
}

// Nobody knows what a process runs that stands still.
func TestStoppedFork(t *testing.T) {
	t.Parallel()
	a := startForks(t, "workers")
	names := []string{"main", "one", "two", "outer", "inner"}
	for _, n := range names {
		a.from(n)
	}
	two := a.from("two").num("pid")
	syscall.Kill(two, syscall.SIGSTOP)
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("work.cpp", "int left() { return 1; }", "int left() { return 2; }"), "left()")
	if said := a.waitLogFrom(from, "can't tell whether"); !strings.Contains(said, "old code of left(): hcc can't see whether it still runs: a process that the program forked doesn't answer") {
		t.Error(said)
	}
	syscall.Kill(two, syscall.SIGCONT)
	a.poll("the new code", func() bool { return a.from("two")["left"] == "2" })
	said := a.edit("work.cpp", "int right() { return 1; }", "int right() { return 2; }")
	if a.patched(said, "right()"); !strings.Contains(said, "also in 4 processes it forked") {
		t.Error(said)
	}
	for _, n := range names {
		a.want(a.from(n), "left", "2", "right", "2")
	}
}

// Workers that hotcraft can't reach are named, and not harmed.
func TestForksBehind(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, mode, env, says, old string }{
		{"closed files", "workers", "CLOSE=1", "it isn't connected to hcc", "one two outer inner"},
		{"executed again", "exec", "", "it isn't connected to hcc", "helper"},
		{"no signals", "workers", "RESET=1", "can't be stopped safely", "one two outer inner"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			env := []string{c.env}
			if c.name == "no signals" {
				if runtime.GOOS != "linux" {
					t.Skip("macOS suspends threads directly")
				}
				env = append(env, "HOTCRAFT_PAUSE=signals")
			}
			a := startForks(t, c.mode, env...)
			old := strings.Fields(c.old)
			for _, n := range old {
				a.from(n)
			}
			from := len(a.snapshot(&a.log))
			a.patched(a.edit("work.cpp", "int left() { return 1; }", "int left() { return 2; }"), "left()")
			a.want(a.from("main"), "left", "2")
			said := a.waitLogFrom(from, "old code") + strings.Join(a.snapshot(&a.log)[from:], "\n")
			if !strings.Contains(said, c.says) || strings.Contains(said, "also in") {
				t.Errorf("want %q: %s", c.says, said)
			}
			for _, n := range old {
				st := a.from(n)
				if a.want(st, "left", "1"); !strings.Contains(said, st["pid"]) {
					t.Errorf("%s, pid %s, isn't named: %s", n, st["pid"], said)
				}
			}
		})
	}
}

// What a fork has a pointer to is looked up in that fork.
func TestForksPointers(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"-O0", "-O2"} {
		t.Run(level, func(t *testing.T) { t.Parallel(); testForksPointers(t, level) })
	}
}

func testForksPointers(t *testing.T, level string) {
	a := buildFiles(t, map[string]string{
		"main.c": `#include <stdio.h>
#include <string.h>
#include <time.h>
#include <unistd.h>
static long now(void) { struct timespec t; clock_gettime(CLOCK_REALTIME, &t); return t.tv_sec * 1000L + t.tv_nsec / 1000000; }
static const char *const words[] = {"one", "two"};
static const int limits[] = {1, 2};
static const int *kept, *volatile seen;
__attribute__((noinline)) static int scale(int n) { return n * 10; }
__attribute__((noinline)) static int scaled(int n) { return scale(n); }
__attribute__((noinline)) static int limit(int i) { seen = &limits[i]; int n = *seen; seen = 0; return n; }
__attribute__((noinline)) static const char *word(int i) { return words[i]; }
__attribute__((noinline)) static void print(const char *name, int n) {
	char line[200];
	int len = snprintf(line, sizeof line, "name=%s pid=%d n=%d word=%s limit=%d scaled=%d kept=%d t=%ld\n", name, (int)getpid(), n, word(1), limit(1), scaled(n % 2 + 1), kept ? *kept : 0, now());
	if (write(1, line, len) != len) _exit(1);
}
__attribute__((noinline)) static void keep(void) { kept = &limits[0]; }
__attribute__((noinline)) static void work(const char *name) {
	if (!strcmp(name, "keeper")) keep();
	for (int n = 1;; n++) { print(name, n); usleep(10000); }
}
int main(void) {
	if (!fork()) work("keeper");
	if (!fork()) work("worker");
	work("main");
}
`,
	}, func(string) []string { return []string{"-g", level, "-fPIC"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	pid := map[string]string{}
	for _, n := range []string{"main", "worker", "keeper"} {
		pid[n] = a.from(n)["pid"]
	}
	want := func(who string, pairs ...string) {
		t.Helper()
		a.want(a.from(who), append(pairs, "pid", pid[who])...)
	}
	all := func(pairs ...string) {
		t.Helper()
		for n := range pid {
			want(n, pairs...)
		}
	}
	edit := func(forks string, pairs ...string) string {
		t.Helper()
		from := len(a.snapshot(&a.log))
		contains(t, a.edit("main.c", pairs...), "✓ patched", "also in "+forks)
		return strings.Join(a.snapshot(&a.log)[from:], "\n")
	}
	edit("2 processes it forked", `"two"`, `"second"`)
	all("word", "second", "limit", "2")
	edit("2 processes it forked", "scale(int n) { return n * 10; }", "scale(int n, int by) { return n * by; }", "return scale(n);", "return scale(n, 7);")
	all("word", "second")
	for n := range pid {
		if st := a.from(n); st.num("scaled")%7 != 0 {
			t.Errorf("%s has the wrong arguments: %v", n, st)
		}
	}
	edit("the process it forked", "limits[] = {1, 2}", "limits[] = {3, 4}")
	a.waitLog("(pid " + pid["keeper"] + "): kept points to limits, which changed")
	want("main", "limit", "4", "kept", "0")
	want("worker", "limit", "4", "kept", "0")
	want("keeper", "limit", "2", "kept", "1", "word", "second")
	edit("the process it forked", `"second"`, `"third"`)
	want("worker", "word", "third", "limit", "4")
	want("keeper", "word", "second", "limit", "2", "kept", "1")
}

// The hooks of a program carry over its own objects, not those of a fork.
func TestForkKeepsLayout(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "carry", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir, "fork")
	a.poll("two processes", func() bool { return len(a.pids()) == 2 })
	_, program, _ := strings.Cut(a.waitLog("watching"), "pid ")
	fork := itoa(a.pids()[0])
	if fork == program {
		fork = itoa(a.pids()[1])
	}
	said := a.edit("other.cpp", "hero.x * 0", "hero.x * 0 + 5")
	a.patched(said, "extra(game::Hero const&)")
	if !strings.Contains(said, "also in the process it forked") {
		t.Errorf("the fork isn't patched: %s", said)
	}
	a.want(a.of(program), "extra", "5", "size", "16")
	a.want(a.of(fork), "extra", "5", "size", "16")
	if runtime.GOOS == "linux" && a.signals() {
		return // new layouts are refused
	}
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("carry.h", "// NEW", "int hats[4] = {4};"), "round(int)", "*")
	a.waitLogFrom(from, "a struct changed, and only the program's own objects were carried over")
	a.want(a.of(program), "size", "32", "lives", "3,7,3,30")
	a.want(a.of(fork), "size", "16", "lives", "3,7,3,30")

	from = len(a.snapshot(&a.log))
	a.edit("other.cpp", "hero.x * 0 + 5", "hero.x * 0 + 6")
	a.waitLogFrom(from, "a struct changed, and only the program's own objects were carried over")
	a.want(a.of(program), "extra", "6")
	a.want(a.of(fork), "extra", "5", "lives", "3,7,3,30")
}

// Whatever moment a process is forked in, it isn't left with old code.
func TestForkDuringPatch(t *testing.T) {
	t.Parallel()
	a := startForks(t, "steady")
	for v := 2; v <= 12; v++ {
		from := len(a.snapshot(&a.log))
		said := a.edit("work.cpp", fmt.Sprintf("int left() { return %d; }", v-1), fmt.Sprintf("int left() { return %d; }", v), fmt.Sprintf("int right() { return %d; }", v-1), fmt.Sprintf("int right() { return %d; }", v))
		a.patched(said, "left()", "right()")
		if !strings.Contains(said, "it forked") {
			t.Errorf("no forks: %s", said)
		}
		patched := time.Now().UnixMilli()
		time.Sleep(100 * time.Millisecond)
		a.poll("a process to print", func() bool {
			out := a.snapshot(&a.out)
			return parse(out[len(out)-1]).num("t") > int(patched)
		})
		n := 0
		for _, l := range a.snapshot(&a.out) {
			st := parse(l)
			if st.num("left") > st.num("right") {
				t.Errorf("half a patch: %s", l)
			}
			if st.num("t") > int(patched) {
				n++
				if st.num("left") != v {
					t.Fatalf("old code after %q: %s", said, l)
				}
			}
		}
		if n == 0 {
			t.Error("nothing was printed")
		}
		if text := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(text, "old code") {
			t.Errorf("hotcraft lost a process: %s", text)
		}
	}
}

func TestShortForks(t *testing.T) {
	t.Parallel()
	a := startForks(t, "short")
	for v := 2; v <= 7; v++ {
		n := a.next().num("n")
		a.patched(a.edit("work.cpp", fmt.Sprintf("int left() { return %d; }", v-1), fmt.Sprintf("int left() { return %d; }", v), fmt.Sprintf("int right() { return %d; }", v-1), fmt.Sprintf("int right() { return %d; }", v)), "left()", "right()")
		a.poll("more forks", func() bool { return a.next().num("n") > n+100 })
	}
	st := a.next()
	a.want(st, "left", "7", "bad", "0")
	t.Logf("%d forks, the slowest took %d ms", st.num("n"), st.num("slowest"))
	if fds, _ := os.ReadDir(filepath.Join("/proc", itoa(a.cmd.Process.Pid), "fd")); len(fds) > 60 {
		t.Errorf("hotcraft has %d open files", len(fds))
	}
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "old code") {
		t.Errorf("hotcraft complains: %s", log)
	}
}
