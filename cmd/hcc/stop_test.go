package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
	"github.com/hamdiwanis/hotcraft/internal/session"
)

func quietRunner(t *testing.T, started bool) *runner {
	t.Helper()
	r := &runner{life: life{started: started}, intr: make(chan os.Signal, 1), term: make(chan os.Signal, 1), quit: make(chan os.Signal, 1)}
	if started {
		r.program(t, "exec sleep 1000")
	}
	return r
}

func (r *runner) program(t *testing.T, script string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	out, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(script, "echo") {
		out.Read(make([]byte, 1))
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	r.s = &session.Session{Cmd: cmd, Done: make(chan error, 1)}
}

func untilStopped(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-time.After(20 * time.Second):
		return errors.New("nobody stopped the work")
	}
}

func TestDuring(t *testing.T) {
	for name, c := range map[string]struct {
		started bool
		pid     int
		do      func(r *runner)
		want    error
	}{
		"SIGTERM at the start":     {false, 0, func(r *runner) { r.term <- syscall.SIGTERM }, ended{143}},
		"SIGHUP at the start":      {false, 0, func(r *runner) { r.term <- syscall.SIGHUP }, ended{129}},
		"Ctrl-C at the start":      {false, 0, func(r *runner) { r.intr <- syscall.SIGINT }, ended{130}},
		"Ctrl-\\ at the start":     {false, 0, func(r *runner) { r.quit <- syscall.SIGQUIT }, ended{131}},
		"Ctrl-C while attaching":   {false, 1, func(r *runner) { r.intr <- syscall.SIGINT }, ended{130}},
		"SIGTERM for the program":  {true, 0, func(r *runner) { r.term <- syscall.SIGTERM }, errStopped},
		"Ctrl-\\ for the program":  {true, 0, func(r *runner) { r.quit <- syscall.SIGQUIT }, errStopped},
		"Ctrl-C to leave":          {true, 1, func(r *runner) { r.intr <- syscall.SIGINT }, errStopped},
		"the program's end":        {true, 0, func(r *runner) { r.s.Done <- nil }, errStopped},
		"Ctrl-C and the end of it": {true, 0, func(r *runner) { r.intr <- syscall.SIGINT; r.s.Done <- nil }, errStopped},
	} {
		for _, when := range []string{"before", "meanwhile"} {
			t.Run(name+", "+when, func(t *testing.T) {
				r := quietRunner(t, c.started)
				r.pid = c.pid
				if when == "before" {
					c.do(r)
				}
				err := r.during(nil, func(ctx context.Context) error {
					if when == "meanwhile" {
						c.do(r)
					}
					return untilStopped(ctx)
				})
				if err != c.want {
					t.Errorf("got %v, want %v", err, c.want)
				}
				if c.started && !r.ordered && len(r.term)+len(r.quit)+len(r.s.Done)+len(r.intr) == 0 {
					t.Error("nothing is left for the main loop")
				}
			})
		}
	}
}

func TestDuringGoesOn(t *testing.T) {
	r := quietRunner(t, true)
	r.intr <- os.Interrupt
	err := r.during(nil, func(ctx context.Context) error {
		r.intr <- os.Interrupt
		time.Sleep(100 * time.Millisecond)
		return ctx.Err()
	})
	if err != nil {
		t.Errorf("Ctrl-C for a program that goes on: %v", err)
	}

	// Too late to stop it: the result counts.
	bad := errors.New("a hook crashed")
	for _, want := range []error{nil, bad} {
		err := r.during(nil, func(ctx context.Context) error {
			r.term <- syscall.SIGTERM
			<-ctx.Done()
			return want
		})
		if err != want || !r.ordered {
			t.Errorf("got %v, want %v", err, want)
		}
		r.ordered = false
	}
}

func TestDuringNeverHangs(t *testing.T) {
	r := quietRunner(t, false)
	hang := make(chan struct{})
	defer close(hang)
	err := r.during(nil, func(context.Context) error {
		r.term <- syscall.SIGTERM
		<-hang
		return nil
	})
	if err != (ended{143}) {
		t.Error(err)
	}
}

// A debugger can keep the program from answering, and the work from ending.
func TestStopStuck(t *testing.T) {
	for name, wait := range map[string]func(r *runner, f func()){
		"during": func(r *runner, f func()) {
			r.during(nil, func(context.Context) error { f(); return nil })
		},
		"wait": (*runner).wait,
	} {
		for _, twice := range []bool{false, true} {
			t.Run(fmt.Sprint(name, ", twice ", twice), func(t *testing.T) {
				t.Parallel()
				r := quietRunner(t, true)
				r.program(t, "trap '' TERM; echo; while :; do sleep 0.1; done")
				start := time.Now()
				r.term <- syscall.SIGTERM
				if twice {
					go func() {
						time.Sleep(200 * time.Millisecond)
						r.term <- syscall.SIGTERM
					}()
				}
				if name == "during" {
					<-r.term // or it wouldn't start
				}
				wait(r, func() {
					if name == "during" {
						r.term <- syscall.SIGTERM
					}
					r.s.Cmd.Wait()
				})
				if d := time.Since(start); !r.ordered || (d < patience) != twice {
					t.Errorf("ordered %v, and it took %v", r.ordered, d)
				}
			})
		}
	}
}

func TestInsist(t *testing.T) {
	if os.Getenv("HCC_TEST_INSIST") != "" {
		runtime.GOMAXPROCS(1)
		(&runner{}).insist()
		syscall.Kill(os.Getpid(), syscall.SIGINT)
		time.Sleep(3 * patience)
		os.Exit(1)
	}
	t.Parallel()
	cmd := exec.Command(os.Args[0], "-test.run=TestInsist$")
	cmd.Env = append(os.Environ(), "HCC_TEST_INSIST=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("the signal was lost: %v\n%s", err, out)
	}
}

func TestOnMain(t *testing.T) {
	r := quietRunner(t, true)
	err := r.during(nil, func(ctx context.Context) error {
		r.onMain(func() { r.started = false })
		r.intr <- os.Interrupt
		return untilStopped(ctx)
	})
	if err != (ended{130}) {
		t.Error(err)
	}
}

func TestOnMainWhileWaiting(t *testing.T) {
	r, n := quietRunner(t, true), 0
	add := func() { r.onMain(func() { n++ }) }
	add()
	r.wait(func() {
		add()
		r.onMain(func() { r.wait(add) })
		add()
	})
	if add(); n != 5 {
		t.Errorf("%d of 5 ran", n)
	}
}

func TestDuringSave(t *testing.T) {
	r := quietRunner(t, true)
	file := filepath.Join(t.TempDir(), "a.c")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("one")
	now := stamps([]string{file})
	if err := r.during(now, func(ctx context.Context) error {
		time.Sleep(100 * time.Millisecond)
		return ctx.Err()
	}); err != nil {
		t.Errorf("without a save: %v", err)
	}
	var saved time.Time
	err := r.during(now, func(ctx context.Context) error {
		time.Sleep(50 * time.Millisecond)
		saved = time.Now()
		write("the second one")
		return untilStopped(ctx)
	})
	if err != session.ErrStale {
		t.Errorf("got %v, want %v", err, session.ErrStale)
	}
	if r.noticed.Before(saved) {
		t.Errorf("the save is counted from %v before it", saved.Sub(r.noticed))
	}
}

func TestLastSave(t *testing.T) {
	dir, began := t.TempDir(), time.Now().Add(-time.Hour)
	files := []string{filepath.Join(dir, "gone")}
	for name, at := range map[string]time.Duration{"old": -2 * time.Hour, "one": -time.Minute, "two": -time.Second, "ahead": time.Hour} {
		f := filepath.Join(dir, name)
		if err := errors.Join(os.WriteFile(f, nil, 0o600), os.Chtimes(f, time.Time{}, time.Now().Add(at))); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if d := time.Since(lastSave(files, began)); d < time.Second || d > 30*time.Second {
		t.Errorf("%v ago, want a second", d)
	}
	if got := lastSave(nil, began); got != began {
		t.Errorf("got %v, want %v", got, began)
	}
}

func TestStopBuild(t *testing.T) {
	for _, live := range []bool{true, false} {
		dir := t.TempDir()
		r := quietRunner(t, false)
		r.command = "cd '" + dir + "'; echo $$ > pid; sleep 1000 & wait"
		go func() {
			for !exists(filepath.Join(dir, "pid")) {
				time.Sleep(5 * time.Millisecond)
			}
			r.term <- syscall.SIGTERM
		}()
		if _, err := r.build(live); err != (ended{143}) {
			t.Errorf("live %v: %v", live, err)
		}
		r.unlock()
		b, _ := os.ReadFile(filepath.Join(dir, "pid"))
		if out, _ := os.ReadFile("/proc/" + strings.TrimSpace(string(b)) + "/cmdline"); len(out) > 0 {
			t.Errorf("live %v: it still runs: %q", live, out)
		}
	}
}

func exists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Size() > 0
}

// The program may go on for some seconds after the signal.
func TestOrdersAtTheEnd(t *testing.T) {
	r := quietRunner(t, true)
	r.ordered, r.command = true, "echo built"
	for _, cmd := range []string{"restart", "patch", "result", "retry", "resume"} {
		if _, err := r.request(control.Request{Cmd: cmd}); err != errEnding {
			t.Errorf("hcc %s: got %v", cmd, err)
		}
	}
}

// hcc sees the signal after the request, or while it carries it out.
func TestOrdersWithSignal(t *testing.T) {
	r := quietRunner(t, true)
	r.term <- syscall.SIGTERM
	for _, cmd := range []string{"restart", "patch", "result", "resume"} {
		if _, err := r.request(control.Request{Cmd: cmd}); err != errEnding {
			t.Errorf("hcc %s: got %v", cmd, err)
		}
	}
	for _, cmd := range []string{"patch", "result"} {
		if v, err := r.saves(cmd); err != errEnding {
			t.Errorf("hcc %s, already begun: got %v, %v", cmd, v, err)
		}
	}
}

func (r *runner) listens(t *testing.T) control.Session {
	t.Helper()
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
	r.up, r.args, r.exe = true, []string{"app"}, "app"
	if r.control, err = control.Listen(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.control.Close)
	return control.Sessions()[0]
}

// Others can always ask how it is.
func TestStatusWhileBusy(t *testing.T) {
	r := quietRunner(t, true)
	s := r.listens(t)
	ask := func() {
		for _, cmd := range slices.Repeat([]string{"status", "watch"}, 10) {
			var st control.Status
			if err := s.Call(cmd, nil, &st, 5*time.Second); err != nil || st.HCC != os.Getpid() {
				t.Errorf("%s: %+v, %v", cmd, st, err)
			}
		}
		if err := s.Call("result", nil, nil, 200*time.Millisecond); err == nil {
			t.Error("the result came before the end")
		}
	}
	r.wait(ask)
	if err := r.during(nil, func(context.Context) error { ask(); return nil }); err != nil {
		t.Error(err)
	}
}

// While hcc is at work, it tells of the saves that it hasn't looked at yet.
func TestStatusOfSaves(t *testing.T) {
	r, dir := quietRunner(t, true), t.TempDir()
	s := r.listens(t)
	r.waiting = true
	file := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(file(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.c", "one")
	write("b.c", "one")
	r.s.Inputs = []string{file("a.c"), file("b.c")}
	r.seen = stamps(r.s.Inputs)
	r.hold = hold{on: true, texts: map[string]text{}, frame: map[string]bool{file("b.c"): true}}
	r.remember(r.seen)
	ask := func(want ...string) {
		t.Helper()
		var st control.Status
		if err := s.Call("status", nil, &st, 5*time.Second); err != nil || !slices.Equal(st.Changed, want) {
			t.Errorf("%v waits, want %v (%v)", st.Changed, want, err)
		}
	}
	r.wait(func() {
		ask()
		write("a.c", "a longer one")
		ask(file("a.c"), file("b.c"))
		write("a.c", "one")
		ask()
	})
}

// Something can keep a program that crashed from ending, such as a large core file.
func TestCrashThenKilled(t *testing.T) {
	r := quietRunner(t, true)
	r.args, r.ordered, r.hopeless = []string{""}, true, &session.Crash{Signal: syscall.SIGSEGV, Hopeless: "it was told to end"}
	r.s.Cmd.Process.Kill()
	if err := r.over(r.s.Cmd.Wait()); err != (ended{139}) {
		t.Errorf("got %v", err)
	}
	if r.latest.Event != "crashed" || r.latest.Signal != "segmentation fault" {
		t.Errorf("got %+v", r.latest)
	}
}

// Ctrl-C is the normal end.
func TestEndedBySignal(t *testing.T) {
	for _, c := range []struct {
		sig     syscall.Signal
		ordered bool
		want    string
	}{
		{syscall.SIGINT, false, ""},
		{syscall.SIGTERM, true, ""},
		{syscall.SIGTERM, false, "hcc ✗ a signal ended the program (terminated)\n"},
		{syscall.SIGSEGV, false, "hcc ✗ the program crashed (segmentation fault)\n"},
	} {
		said, r := said(t), quietRunner(t, true)
		r.args, r.ordered = []string{""}, c.ordered
		r.s.Cmd.Process.Signal(c.sig)
		if err := r.over(r.s.Cmd.Wait()); err != (ended{128 + int(c.sig)}) || said() != c.want {
			t.Errorf("%v: %v, said %q", c.sig, err, said())
		}
	}
}

func TestDebuggerLetsGo(t *testing.T) {
	r := quietRunner(t, true)
	r.held = true
	if r.overdue(); r.killed || r.held || r.kill == nil {
		t.Errorf("the program got no time to end: %+v", r.life)
	}
	if r.overdue(); !r.killed {
		t.Error("it can go on for good")
	}
}

func TestBeat(t *testing.T) {
	for name, paces := range map[string][]time.Duration{
		"same":    {20 * time.Millisecond},
		"changes": {20 * time.Millisecond, 100 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBeat(time.Hour)
			defer b.Stop()
			ticks := 0
			for end := time.Now().Add(5 * time.Second); ticks < 3 && time.Now().Before(end); time.Sleep(time.Millisecond) {
				for _, p := range paces {
					b.set(p)
				}
				select {
				case <-b.C:
					b.came()
					ticks++
				default:
				}
			}
			if ticks < 3 {
				t.Errorf("%d ticks", ticks)
			}
		})
	}
}
