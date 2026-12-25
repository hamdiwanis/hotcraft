package child

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

var errStop = errors.New("stop")

func running(pid int) bool {
	for _, p := range processes() {
		if p.pid == pid {
			return true
		}
	}
	return false
}

// begin runs a script in the background and returns once it has written its
// pids to a file.
func begin(t *testing.T, alone bool, script string) (pids []int, stop func() error) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	if alone {
		Alone(cmd)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cmd) }()
	stop = func() error { cancel(errStop); return <-done }
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(dir, "pids")); err == nil {
			for _, f := range strings.Fields(string(b)) {
				n, _ := strconv.Atoi(f)
				pids = append(pids, n)
				t.Cleanup(func() {
					if running(n) {
						syscall.Kill(n, syscall.SIGKILL)
					}
				})
			}
			return pids, stop
		}
		if time.Now().After(end) {
			t.Fatal("the script doesn't start")
		}
	}
}

func modes(t *testing.T, test func(t *testing.T, alone bool)) {
	for _, alone := range []bool{true, false} {
		t.Run(fmt.Sprintf("alone %v", alone), func(t *testing.T) {
			t.Parallel()
			test(t, alone)
		})
	}
}

func TestStopAll(t *testing.T) {
	modes(t, func(t *testing.T, alone bool) {
		pids, stop := begin(t, alone, `sleep 1001 & a=$!
sh -c 'trap "" TERM; sleep 1002 & echo $! > deaf; wait; wait; sleep 1003' & b=$!
while [ ! -s deaf ]; do sleep 0.01; done
echo $$ $a $b $(cat deaf) > new; mv new pids; wait`)
		start := time.Now()
		if err := stop(); err != errStop {
			t.Errorf("Run returned %v", err)
		}
		if d := time.Since(start); d < Grace || d > 5*Grace {
			t.Errorf("it took %v, and one is deaf", d)
		}
		for _, p := range pids {
			if running(p) {
				t.Errorf("%d of %v still runs", p, pids)
			}
		}
	})
}

// The shell ends at once, and make still deletes the file that isn't complete.
func TestTimeToCleanUp(t *testing.T) {
	modes(t, func(t *testing.T, alone bool) {
		dir := t.TempDir()
		half := filepath.Join(dir, "half")
		if err := os.WriteFile(half, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		pids, stop := begin(t, alone, `sh -c 'trap "sleep 0.3; rm `+half+`; exit 1" TERM; echo $$ > new; mv new pids; while :; do sleep 0.01; done'; true`)
		if err := stop(); err != errStop {
			t.Errorf("Run returned %v", err)
		}
		if _, err := os.Stat(half); err == nil || running(pids[0]) {
			t.Errorf("it had no time to clean up: %v, running: %v", err, running(pids[0]))
		}
	})
}

func TestEnds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := Run(ctx, exec.Command("true")); err != nil {
		t.Error(err)
	}
	if err := Run(ctx, exec.Command("sh", "-c", "exit 3")); err == nil || err.Error() != "exit status 3" {
		t.Error(err)
	}
	if err := Run(ctx, exec.Command("no-such-command")); !errors.Is(err, exec.ErrNotFound) {
		t.Error(err)
	}
	ended, cancel := context.WithCancelCause(ctx)
	cancel(errStop)
	file := filepath.Join(t.TempDir(), "x")
	if err := Run(ended, exec.Command("touch", file)); err != errStop {
		t.Error(err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Error("it ran after the end")
	}
}

func TestServer(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	cmd := Alone(exec.Command("sh", "-c", "sleep 1004 & echo $!"))
	cmd.Stdout = &out
	if err := Run(context.Background(), cmd); err != nil {
		t.Error(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil || !running(pid) {
		t.Fatalf("no server %q", out.String())
	}
	syscall.Kill(pid, syscall.SIGKILL)
}

func TestFamily(t *testing.T) {
	all := []process{{9, 7, 9, "c"}, {5, 1, 5, "a"}, {7, 5, 7, "b"}, {6, 1, 5, "a"}, {8, 1, 8, "d"}, {4, 1, 4, "e"}}
	got := family(all, 5, map[id]bool{{8, "d"}: true, {4, "before"}: true})
	if want := "[{5 a} {7 b} {6 a} {8 d} {9 c}]"; fmt.Sprint(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

// macOS has only ps, and its options are the same here.
func TestPS(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("there is no ps")
	}
	me := process{pid: os.Getpid(), parent: os.Getppid(), group: syscall.Getpgrp()}
	for _, all := range [][]process{ps(), processes()} {
		found := false
		for _, p := range all {
			if p.pid == me.pid {
				me.began, found = p.began, true
				if p != me || p.began == "" {
					t.Errorf("got %v, want %v", p, me)
				}
			}
		}
		if !found {
			t.Errorf("not among %d processes", len(all))
		}
	}
}
