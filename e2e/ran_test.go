package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

// watched is a program that is watched for what a press of its button runs.
type watched struct {
	*app
	*session.Session
	lines chan string
	n     int // presses
}

func watch(t *testing.T, a *app, args ...string) *watched {
	t.Helper()
	s, lines := open(t, a, args...)
	<-lines // it may not see the button before
	return &watched{app: a, Session: s, lines: lines}
}

// press presses the button and returns what the program prints then.
func (w *watched) press() state {
	w.t.Helper()
	w.n++
	syscall.Kill(int(w.Conn.PID), syscall.SIGUSR1)
	for end := time.Now().Add(wait()); time.Now().Before(end); {
		l, ok := <-w.lines
		if !ok {
			w.t.Fatalf("the program ended: %v", <-w.Done)
		}
		if st := parse(l); st["pressed"] == itoa(w.n) {
			return st
		}
	}
	w.t.Fatal("the program doesn't see the button")
	return nil
}

// ran returns what a press runs, as "name file:line calls".
func (w *watched) ran() (*session.Ran, []string) {
	w.t.Helper()
	if _, err := w.Watch(); err != nil {
		w.t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := w.Quiet(); err != nil {
		w.t.Fatal(err)
	}
	w.press()
	return w.stop()
}

func (w *watched) stop() (*session.Ran, []string) {
	w.t.Helper()
	r, err := w.Ran()
	if err != nil {
		w.t.Fatal(err)
	}
	var out []string
	for _, f := range r.Functions {
		out = append(out, fmt.Sprintf("%s %s:%d %d", f.Name, filepath.Base(f.File), f.Line, f.Calls))
	}
	return r, out
}

// where returns the line of a text in a source file.
func (a *app) where(file, text string) int {
	b, _ := os.ReadFile(filepath.Join(a.dir, file))
	before, _, ok := strings.Cut(string(b), text)
	if !ok {
		a.t.Fatalf("%q isn't in %s", text, file)
	}
	return strings.Count(before, "\n") + 1
}

// pressed is what a press runs in the program "ran". Lines are marked with a
// text that is on them.
func (a *app) pressed(jump string) []string {
	lambda := "button(Sound&)::{lambda(int)#1}::operator()(int) const"
	if env("CC", "cc") == "clang" || runtime.GOOS == "darwin" {
		lambda = "button(Sound&)::$_0::operator()(int) const"
	}
	var out []string
	for _, f := range [][]string{
		{"Game::hurt()", "game.h", "void hurt()", "1"},
		{"int doubled<int>(int)", "game.h", "T doubled(T v)", "1"},
		{"on_button(int)", "main.cpp", "static void on_button", "1"},
		{"button(Sound&)", "main.cpp", "static long button", "1"},
		{lambda, "main.cpp", "[](int x)", "1"},
		{"bonus(float)", "rules.cpp", "static int bonus", "1"},
		{"jump(Game&, float)", "rules.cpp", "int jump(", jump},
		{"relay()", "rules.cpp", "void relay()", "1"},
		{"points()", "rules.cpp", "int points()", "1"},
		{"count_down(int)", "rules.cpp", "int count_down(", "7"},
		{"sum(int, ...)", "rules.cpp", "int sum(", "1"},
		{"many(int, int, int, int, int, int, int, double, int)", "rules.cpp", "int many(", "1"},
		{"throws(int)", "rules.cpp", "int throws(", "1"},
		{"thrown()", "rules.cpp", "int thrown()", "1"},
		{"gives_up()", "rules.cpp", "void gives_up()", "1"},
		{"catches(int)", "rules.cpp", "int catches(", "1"},
		{"more()", "rules.cpp", "int more()", "1"},
		{"drain()", "rules.cpp", "void drain()", "1"},
		{"Beep::play(int)", "rules.cpp", "int Beep::play(", "1"},
		{"multiply", "util.c", "int multiply(", "1"},
		{"c_twice", "util.c", "int c_twice(", "1"},
	} {
		if f[3] != "" {
			out = append(out, fmt.Sprintf("%s %s:%d %s", f[0], f[1], a.where(f[1], f[2]), f[3]))
		}
	}
	return out
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("ran:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

const pressResult = "4672468" // the digits that don't depend on the points

// TestRan presses a button while other threads are idle, and wants exactly
// the functions behind it. Its signal handler blocks all signals.
func TestRan(t *testing.T) {
	a := build(t, "ran")
	w := watch(t, a)
	r, got := w.ran()
	same(t, got, a.pressed("1"))
	if r.Idle < 2 || len(r.Blind) > 0 || r.Cut || r.Unfit != nil {
		t.Errorf("%+v", r)
	}
	_, got = w.ran()
	same(t, got, a.pressed("1"))

	// Afterwards, nothing is left of it.
	st := w.press()
	a.want(st, "result", "3000"+pressResult, "points", "30", "lives", "3")
	if _, err := w.Ran(); err == nil {
		t.Error("it still watches")
	}

	// A patched function, further down in its file.
	p := filepath.Join(a.dir, "rules.cpp")
	replace(t, p, "Game game;", "Game game;\n\nstatic int extra() { return 5; }", "g.points += bonus(height);", "g.points += bonus(height) + extra();")
	if _, err := w.Patch(context.Background(), map[string]bool{p: true}, nil); err != nil {
		t.Fatal(err)
	}
	extra := fmt.Sprintf("extra() rules.cpp:%d 1", a.where("rules.cpp", "static int extra()"))
	_, got = w.ran()
	same(t, got, slices.Insert(a.pressed("1"), 5, extra))
	a.want(w.press(), "points", "60", "lives", "3")

	// A save in the middle.
	if _, err := w.Watch(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if err := w.Quiet(); err != nil {
		t.Fatal(err)
	}
	w.press()
	replace(t, p, "return 5; }", "return 90; }")
	if _, err := w.Patch(context.Background(), map[string]bool{p: true}, nil); err != nil {
		t.Fatal(err)
	}
	a.want(w.press(), "points", "175", "lives", "3")
	r, got = w.stop()
	same(t, got, slices.Insert(a.pressed("1"), 5, extra))
	if !r.Cut {
		t.Error("it doesn't say that the save ended it")
	}
	_, got = w.ran()
	same(t, got, slices.Insert(a.pressed("1"), 5, extra))
	a.want(w.press(), "points", "375", "lives", "3")
}

// TestRanLambdas adds a lambda before another one. The compiler gives it the
// other's number.
func TestRanLambdas(t *testing.T) {
	a := build(t, "ran")
	w := watch(t, a)
	_, got := w.ran()
	same(t, got, a.pressed("1"))
	p := filepath.Join(a.dir, "main.cpp")
	replace(t, p, "	std::function<int(int)> callback", "	std::function<int(int)> first = [](int y) { return y; };\n	std::function<int(int)> callback", "callback(1);", "callback(first(1));")
	if _, err := w.Watch(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Patch(context.Background(), map[string]bool{p: true}, nil); err != nil {
		t.Fatal(err)
	}
	if r, _ := w.stop(); !r.Cut {
		t.Error("it doesn't say that the save ended it")
	}
	_, got = w.ran()
	want := a.pressed("1")
	first := strings.NewReplacer("#1", "#2", "$_0", "$_1").Replace(want[4])
	first = strings.Replace(first, fmt.Sprint(a.where("main.cpp", "[](int x)")), fmt.Sprint(a.where("main.cpp", "[](int y)")), 1)
	same(t, got, slices.Insert(want, 4, first))
	a.want(w.press(), "result", "3000"+pressResult)
}

func replace(t *testing.T, path string, pairs ...string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(s, pairs[i]) != 1 {
			t.Fatalf("%q is in %s %d times", pairs[i], path, strings.Count(s, pairs[i]))
		}
		s = strings.Replace(s, pairs[i], pairs[i+1], 1)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRanThreads starts and stops watching 200 times while 8 threads call 64
// of the functions all the time.
func TestRanThreads(t *testing.T) {
	a := build(t, "app")
	w := watch(t, a, "8")
	n := 0
	for end := time.Now().Add(20 * time.Second); n < 200 && time.Now().Before(end); n++ {
		if _, err := w.Watch(); err != nil {
			t.Fatal(err)
		}
		if n%4 == 0 {
			if err := w.Quiet(); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(time.Duration(n%3) * time.Millisecond)
		r, err := w.Ran()
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Functions) > 64+20 {
			t.Fatalf("too many: %v", r.Functions)
		}
	}
	// The last time, long enough for all.
	if _, err := w.Watch(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	_, got := w.stop()
	hot := 0
	for _, f := range got {
		if strings.HasPrefix(f, "h") && strings.Contains(f, " hot.cpp:") {
			hot++
		}
	}
	if hot != 64 {
		t.Errorf("%d of the 64 functions ran: %v", hot, got)
	}
	time.Sleep(50 * time.Millisecond)
	if l, ok := <-w.lines; !ok {
		t.Fatalf("the program ended: %v", <-w.Done)
	} else {
		t.Logf("%d times: %s", n, l)
		a.want(parse(l), "bad", "0")
	}
}

// TestRanAlone has hotcraft end while it watches.
func TestRanAlone(t *testing.T) {
	a := build(t, "ran")
	w := watch(t, a)
	if _, err := w.Watch(); err != nil {
		t.Fatal(err)
	}
	w.press()
	w.Conn.Close()
	time.Sleep(50 * time.Millisecond)
	st := w.press()
	a.want(st, "result", "2000"+pressResult, "points", "20", "lives", "3")
}

// TestRanBlind has a function whose first bytes can't be moved. hotcraft has
// to say so, or it would look as if it didn't run.
func TestRanBlind(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("only the longer jump of x86-64 can end in a loop")
	}
	a := buildWith(t, "ran", func(string) []string { return []string{"-g", "-O0", "-fcf-protection=none"} })
	w := watch(t, a)
	r, got := w.ran()
	want := a.pressed("1")
	if slices.Contains(r.Blind, "drain()") {
		want = slices.DeleteFunc(want, func(l string) bool { return strings.HasPrefix(l, "drain()") })
	}
	same(t, got, want)
	a.want(w.press(), "result", "2000"+pressResult)
}

// TestRanOptimised checks that watching doesn't harm a program whose
// functions start in other ways.
func TestRanOptimised(t *testing.T) {
	for _, level := range []string{"-O1", "-O2", "-O3"} {
		t.Run(level, func(t *testing.T) {
			a := buildWith(t, "ran", func(string) []string { return []string{"-g", level} })
			w := watch(t, a)
			r, got := w.ran()
			if r.Unfit == nil {
				t.Error("it doesn't say that functions may be missing")
			}
			t.Log(got, r.Blind)
			a.want(w.press(), "result", "2000"+pressResult, "points", "20", "lives", "3")
		})
	}
}

// TestRanDeoptimized watches functions that have several versions.
func TestRanDeoptimized(t *testing.T) {
	a := buildWith(t, "ran", func(string) []string { return []string{"-g", "-O2"} })
	w := watch(t, a)
	_, before := w.ran()
	if _, err := w.Watch(); err != nil {
		t.Fatal(err)
	}
	res, err := w.Deoptimize(context.Background(), "rules.cpp")
	if err != nil && a.blind(err.Error()) {
		t.Skip(err)
	} else if err != nil {
		t.Fatal(err)
	}
	if f := "count_down(int)"; !slices.Contains(slices.Concat(res.Patched, res.Stay), f) {
		t.Errorf("%s isn't in %q or %q", f, res.Patched, res.Stay)
	}
	w.press()
	if r, _ := w.stop(); !r.Cut {
		t.Error("it doesn't say that the new code ended it")
	}
	_, got := w.ran()
	for _, f := range a.pressed("1") {
		small := slices.ContainsFunc(res.Stay, func(n string) bool { return strings.HasPrefix(f, n+" ") })
		once := strings.TrimSuffix(f, " 7") + " 1" // gcc's new code calls itself directly
		if strings.Contains(f, "rules.cpp") && !small && !slices.Contains(got, f) && !slices.Contains(got, once) {
			t.Errorf("%s isn't in %q", f, got)
		}
	}
	if _, err := w.Optimize(context.Background(), "rules.cpp"); err != nil {
		t.Fatal(err)
	}
	_, got = w.ran()
	same(t, got, before)
	a.want(w.press(), "result", "5000"+pressResult, "points", "50", "lives", "3")
}

// TestLoopAtStart edits a function that waits in a loop which begins in its
// first 5 bytes, where the jump to the new code goes.
func TestLoopAtStart(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "ran", func(string) []string {
		if runtime.GOARCH != "amd64" {
			return []string{"-g", "-O0"}
		}
		return []string{"-g", "-O0", "-fcf-protection=none"}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	before := a.next()
	said := a.edit("main.cpp", "idled += nap()", "idled += 2 * nap()")
	if !strings.Contains(said, "patched idle()") && !strings.Contains(said, "idle() has a loop at its very start") {
		t.Error(said)
	}
	a.want(a.next(), "pid", before["pid"])
	a.edit("main.cpp", "idled += 2 * nap()", "idled += nap()")
	a.patched(a.edit("main.cpp", "slept += nap()", "slept += 2 * nap()"), "frame()")
	a.want(a.next(), "pid", before["pid"])
}
