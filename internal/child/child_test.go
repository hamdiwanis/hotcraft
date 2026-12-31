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
				p, _ := os.FindProcess(n) // another program may have the number later
				t.Cleanup(func() { p.Kill() })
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
func TestTimeToCleanUp(t *testing.T) { modes(t, cleansUp) }

// On a busy Mac, ps takes a while.
func TestTimeToCleanUpSlowly(t *testing.T) {
	path, err := exec.LookPath("ps")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\nsleep 1.2\nexec "+path+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	cleansUp(t, true)
}

func cleansUp(t *testing.T, alone bool) {
	dir := t.TempDir()
	half := filepath.Join(dir, "half")
	if err := os.WriteFile(half, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pids, stop := begin(t, alone, `sh -c 'trap "sh -c \"sleep 0.3; rm `+half+`\"; exit 1" TERM; echo $$ > new; mv new pids; while :; do sleep 0.01; done'; true`)
	if err := stop(); err != errStop {
		t.Errorf("Run returned %v", err)
	}
	if _, err := os.Stat(half); err == nil || running(pids[0]) {
		t.Errorf("it had no time to clean up: %v, running: %v", err, running(pids[0]))
	}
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
	all := []process{{9, 7, 9, "c", 0}, {5, 1, 5, "a", 0}, {7, 5, 7, "b", 0}, {6, 1, 5, "a", 0}, {8, 1, 8, "d", 0}, {4, 1, 4, "e", 0}}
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
				me.began, me.used, found = p.began, p.used, true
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

func TestPatient(t *testing.T) {
	t.Parallel()
	hurry := make(chan struct{})
	sh := func(script string) *exec.Cmd {
		cmd := Alone(exec.Command("sh", "-c", script))
		cmd.Dir = t.TempDir()
		return cmd
	}
	if out, err := Patient(context.Background(), sh("sleep 1.5; echo done"), hurry); err != nil || out != "done\n" {
		t.Errorf("nobody waits: %q, %v", out, err)
	}
	close(hurry)
	if out, err := Patient(context.Background(), sh("echo done"), hurry); err != nil || out != "done\n" {
		t.Errorf("quick enough: %q, %v", out, err)
	}
	cmd := sh("sleep 1000 & echo $! > pid; wait")
	start := time.Now()
	if _, err := Patient(context.Background(), cmd, hurry); err != ErrStarved {
		t.Errorf("it got no time: %v", err)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("it took %v", d)
	}
	b, err := os.ReadFile(filepath.Join(cmd.Dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	for end := time.Now().Add(20 * time.Second); running(pid); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("what it started still runs")
		}
	}
}

func TestUsed(t *testing.T) {
	t.Parallel()
	cmd := Alone(exec.Command("sh", "-c", "sh -c 'while :; do :; done'; true"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer kill(cmd.Process.Pid)
	for end := time.Now().Add(time.Minute); used(cmd.Process.Pid) < 50*time.Millisecond; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a loop uses no time")
		}
	}
	for s, want := range map[string]time.Duration{"0:00.03": 30 * time.Millisecond, "00:01:02": 62 * time.Second, "12:03.50": 723500 * time.Millisecond, "1-02:03:04": 26*time.Hour + 3*time.Minute + 4*time.Second} {
		if got := clock(s); got != want {
			t.Errorf("%s is %v", s, got)
		}
	}
	for _, c := range []struct {
		got, in time.Duration
		want    bool
	}{{0, time.Second, true}, {200 * time.Millisecond, time.Second, true}, {time.Second / 2, time.Second, false}, {time.Second / 2, 4 * time.Second, true}, {-time.Second, time.Second, false}} {
		if starved(c.got, c.in) != c.want {
			t.Errorf("%v in %v", c.got, c.in)
		}
	}
}
