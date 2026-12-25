package e2e

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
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

// open starts a program without the hcc command. The channel has the latest
// line that the program printed.
func open(t *testing.T, a *app, args ...string) (*session.Session, chan string) {
	t.Helper()
	exe := filepath.Join(a.dir, "app")
	s, err := session.Prepare(a.dir, exe, session.Settings{})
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
	err = s.Start(append([]string{exe}, args...))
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
		r, err := s.Patch(map[string]bool{src: true}, nil)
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
