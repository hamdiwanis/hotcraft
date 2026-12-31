package e2e

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

// TestThreads replaces 64 functions at once, again and again, while 8
// threads call them without a pause.
func TestThreads(t *testing.T) {
	a := start(t, "8")
	for i := 0; i < 30; i++ {
		said := a.edit("hot.cpp", fmt.Sprintf("#define ADD %d\n", i+1), fmt.Sprintf("#define ADD %d\n", i+2))
		if !strings.Contains(said, "patched h00(int), h01(int)") || !strings.Contains(said, "h77(int)") {
			t.Fatalf("save %d: %s", i, said)
		}
	}
	a.want(a.next(), "bad", "0")
}

// TestFlips switches 64 functions between two versions thousands of times
// under 8 threads.
func TestFlips(t *testing.T) {
	flips(t, "app", []string{"8"}, "hot.cpp", "ADD 1\n", "ADD 2\n", "ADD 3\n", 64, 5000)
}

// TestWaitingFlips does the same to a program whose threads wait, take
// signals, start and end.
func TestWaitingFlips(t *testing.T) {
	st, how := flips(t, "blocked", nil, "blocked.c", "return 1; }", "return 2; }", "return 3; }", 1, 2000)
	t.Logf("%v", st)
	checkStuck(t, st)
	calls := []string{"read", "sem", "lost"}
	if how == "" {
		calls = append(calls, "poll", "select", "sleep", "recv", "epoll", "sigwait", "semop", "early")
	}
	for _, c := range calls {
		if st[c] != "0" {
			t.Errorf("%s=%s, want 0", c, st[c])
		}
	}
}

// TestSoakSaves saves a small file 1,000 times, in pools so small that several
// fill up.
func TestSoakSaves(t *testing.T) {
	t.Setenv("HOTCRAFT_POOL", "2621440")
	a := build(t, "soak")
	s, lines := open(t, a)
	src := filepath.Join(a.dir, "tiny.c")
	b, _ := os.ReadFile(src)
	text := string(b)
	save := func(pairs ...string) *session.Result {
		t.Helper()
		text = strings.NewReplacer(pairs...).Replace(text)
		os.WriteFile(src, []byte(text), 0o644)
		r, err := s.Patch(t.Context(), map[string]bool{src: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	sees := func(value, kept string) {
		t.Helper()
		var st state
		for end := time.After(wait()); st["value"] != value || st["kept"] != kept; {
			select {
			case l := <-lines:
				st = parse(l)
			case <-end:
				t.Fatalf("the program says %v, want value=%s kept=%s", st, value, kept)
			}
		}
	}
	use := func() (heap, disk int64) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		filepath.WalkDir(s.Dir(), func(_ string, d os.DirEntry, _ error) error {
			if i, err := d.Info(); err == nil && !d.IsDir() {
				disk += i.Size()
			}
			return nil
		})
		return int64(m.HeapAlloc), disk
	}
	ran := func() {
		t.Helper()
		if _, err := s.Watch(); err != nil {
			t.Fatal(err)
		}
		if err := s.Quiet(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
		if r, err := s.Ran(); err != nil || r.Idle+len(r.Functions) < 2 {
			t.Fatalf("what ran: %+v %v", r, err)
		}
	}

	began := time.Now()
	save("static int step(void) { return 1", "static int added = 5;\nstatic int first(void) { return added + 2; }\nstatic int step(void) { return 1 + first() - 7",
		"{ return total", "{ kept = first; return total")
	var heap, disk int64
	warned, rooms := 0, map[uint64]bool{}
	for n := 2; n <= 1000; n++ {
		r := save(fmt.Sprintf("{ return %d +", n-1), fmt.Sprintf("{ return %d +", n))
		if !slices.Equal(r.Patched, []string{"step"}) {
			t.Fatalf("save %d patched %v", n, r.Patched)
		}
		for _, text := range r.Filling {
			warned++
			if !strings.Contains(text, "% full; hcc has reserved more") {
				t.Errorf("save %d: %s", n, text)
			}
		}
		rooms[s.Rooms()[0].CodeSize] = true
		switch n {
		case 100:
			heap, disk = use()
		case 499: // the thread that starts at 500 is in the code of this save
			save("usleep(1000)", "usleep(2000)")
		case 501:
			ran()
			r := save("usleep(2000)", "usleep(3000)")
			moved := slices.Clone(r.Moved)
			for end := time.Now().Add(wait()); r.Signals == "" && !slices.Contains(moved, "spin") && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				moved = append(moved, s.Look().Moved...)
			}
			if r.Signals == "" && !slices.Contains(moved, "spin") {
				t.Errorf("the loop in a new pool didn't get the new code: moved %v, %v", moved, r.Why)
			}
		}
		if n%100 == 0 {
			sees(itoa(n), "7")
		}
	}
	took := time.Since(began)
	save("added + 2", "added + 3")
	sees("1001", "8")
	ran()

	heap2, disk2 := use()
	t.Logf("1000 saves in %v. hcc's memory: %d KiB after 100 saves, %d KiB after 1000; its files: %d and %d KiB; the program's memory for patches: %+v in %d pools",
		took.Round(time.Millisecond), heap>>10, heap2>>10, disk>>10, disk2>>10, s.Rooms()[0], len(rooms))
	if len(rooms) < 3 || warned < len(rooms)-1 {
		t.Errorf("%d pools and %d warnings", len(rooms), warned)
	}
	if heap2 > heap+4<<20 || disk2 > disk+8<<20 {
		t.Error("hcc keeps too much of old saves")
	}
}

// TestSoakFull has no memory for a second pool near the program.
func TestSoakFull(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only on Linux does the program take that memory")
	}
	t.Parallel()
	a := build(t, "soak")
	a.env = append(a.env, "HOTCRAFT_POOL=2621440")
	a.start("", []string{"-build", "sh '" + a.dir + "/build.sh'"}, "crowded")
	was := a.next()
	a.patched(a.edit("tiny.c", "{ return 1", "{ __asm__(\".rept 50000\\nnop\\n.endr\"); return 1"), "step")
	warned := false
	for n := 2; n < 40; n++ {
		from := len(a.snapshot(&a.log))
		said := a.edit("tiny.c", fmt.Sprintf("return %d;", n-1), fmt.Sprintf("return %d;", n))
		if !strings.Contains(said, "a restart is needed") {
			a.patched(said, "step")
			warned = warned || strings.Contains(said, "full, and no more is free near the program: the program needs a restart before long")
			continue
		}
		if !strings.Contains(said, "the memory for new code is full, and no more is free near the program") || !warned {
			t.Errorf("warned %v, then: %s", warned, said)
		}
		a.waitLogFrom(from, "● restarted")
		now := a.next()
		a.want(now, "value", itoa(n))
		if now["pid"] == was["pid"] {
			t.Errorf("still the old process: %v", now)
		}
		a.patched(a.edit("tiny.c", fmt.Sprintf("return %d;", n), "return 77;"), "step")
		a.want(a.next(), "value", "77")
		return
	}
	t.Error("the memory for new code never got full")
}

// TestSoakTaken has a program that takes the memory for new code first.
func TestSoakTaken(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only on Linux does the program take that memory")
	}
	t.Parallel()
	a := build(t, "soak")
	a.start("", nil, "all")
	was := a.next()
	a.refused(a.edit("tiny.c", "return 1;", "return 2;"), "the program uses the memory that new code should get")
	a.want(a.next(), "value", "1", "pid", was["pid"])
}

// open starts a program without the hcc command. The channel has the latest
// line that the program printed.
func open(t *testing.T, a *app, args ...string) (*session.Session, chan string) {
	t.Helper()
	exe := filepath.Join(a.dir, "app")
	s, err := session.Prepare(context.Background(), a.dir, exe, session.Settings{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	err = s.Start(context.Background(), append([]string{exe}, args...))
	os.Stdout = stdout
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Cmd.Process.Kill() })
	lines := make(chan string, 1)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(r); sc.Scan(); {
			select {
			case <-lines: // keep only the latest
			default:
			}
			lines <- sc.Text()
		}
	}()
	return s, lines
}

// flips patches in two versions of some functions and then switches between
// them. It returns the program's last state, and why signals were used, if so.
func flips(t *testing.T, program string, args []string, file, old, v1, v2 string, funcs, times int) (state, string) {
	a := build(t, program)
	s, lines := open(t, a, args...)
	exited := s.Done

	src := filepath.Join(a.dir, file)
	text, _ := os.ReadFile(src)
	var versions [2][][2]uint64
	how := ""
	for i, v := range []string{v1, v2} {
		os.WriteFile(src, []byte(strings.Replace(string(text), old, v, 1)), 0o644)
		r, err := s.Patch(context.Background(), map[string]bool{src: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Patched) != funcs {
			t.Fatalf("patched %d functions, want %d", len(r.Patched), funcs)
		}
		versions[i], how = r.Jumps, r.Signals
	}
	checkPtrace(t, how != "")
	var stopped, worst time.Duration
	n, end := 0, time.Now().Add(20*time.Second)
	for ; n < times && time.Now().Before(end); n++ {
		d, err := s.Redirect(versions[n%2])
		if err != nil {
			select {
			case e := <-exited:
				t.Fatalf("flip %d: %v; the program ended: %v", n, err, e)
			case <-time.After(time.Second):
				t.Fatalf("flip %d: %v", n, err)
			}
		}
		stopped, worst = stopped+d, max(worst, d)
	}
	time.Sleep(200 * time.Millisecond)
	select {
	case err := <-exited:
		t.Fatalf("the program ended after %d flips: %v", n, err)
	default:
	}
	t.Logf("%d flips of %d functions; stopped for %v on average, %v at worst; signals: %q", n, funcs, stopped/time.Duration(n), worst, how)
	return parse(<-lines), how
}
