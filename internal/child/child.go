// Package child runs commands that can be stopped, with all that they started.
package child

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Grace is how long a command may take to end when it is asked to.
const Grace = time.Second

// ErrStarved is why Patient has given up.
var ErrStarved = errors.New("other programs left it hardly any processor time")

// Run is like cmd.Run, but when ctx ends, so does the command, and Run returns
// the cause. The command is asked first: compilers and build tools delete what
// is half made then.
func Run(ctx context.Context, cmd *exec.Cmd) error { return run(ctx, cmd, nil) }

func run(ctx context.Context, cmd *exec.Cmd, hurry <-chan struct{}) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	cmd.WaitDelay = Grace // for a server that it leaves behind
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	pid, err := cmd.Process.Pid, error(nil)
	var tick <-chan time.Time
	var since time.Time
	var before time.Duration
	for err == nil {
		select {
		case err := <-done:
			if errors.Is(err, exec.ErrWaitDelay) {
				return nil
			}
			return err
		case <-ctx.Done():
			stop(pid)
			cmd.Process.Kill()
			err = context.Cause(ctx)
		case <-hurry:
			t := time.NewTicker(Grace)
			defer t.Stop()
			hurry, tick, since, before = nil, t.C, time.Now(), used(pid)
		case <-tick:
			now := used(pid)
			if starved(now-before, time.Since(since)) {
				kill(pid)
				err = ErrStarved
			}
			since, before = time.Now(), now
		}
	}
	select {
	case <-done:
	case <-time.After(Grace): // it waits in the kernel
	}
	return err
}

func Output(ctx context.Context, cmd *exec.Cmd) (string, error) { return Patient(ctx, cmd, nil) }

// Patient is like Output. But once hurry is closed, it ends a command that gets
// hardly any processor time, at once, and returns ErrStarved.
func Patient(ctx context.Context, cmd *exec.Cmd, hurry <-chan struct{}) (string, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := run(ctx, cmd, hurry)
	if err != nil && (ctx.Err() != nil || errors.Is(err, ErrStarved)) {
		return "", err // it may still write
	}
	return out.String(), err
}

func starved(got, in time.Duration) bool { return got >= 0 && got < in/4 }

// used returns the processor time of a command and of all that it started. It
// can be less than before: some of them may have ended.
func used(pid int) (sum time.Duration) {
	all := processes()
	in := map[int]bool{}
	for _, i := range family(all, pid, nil) {
		in[i.pid] = true
	}
	for _, p := range all {
		if in[p.pid] {
			sum += p.used
		}
	}
	return sum
}

func kill(pid int) {
	syscall.Kill(-pid, syscall.SIGKILL)
	for _, p := range family(processes(), pid, nil) {
		syscall.Kill(p.pid, syscall.SIGKILL)
	}
}

// Alone gives a command a process group of its own: Ctrl-C in the terminal
// doesn't reach it then, and it can't read from there.
func Alone(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

type process struct {
	pid, parent, group int
	began              string
	used               time.Duration // processor time, on Linux also of what it has waited for
}

// id stays with a process. Its pid can be another one's later.
type id struct {
	pid   int
	began string
}

func stop(pid int) {
	known := map[id]bool{} // whether it was asked
	for t := time.Now(); time.Since(t) < 2*Grace; time.Sleep(10 * time.Millisecond) {
		late := time.Since(t) > Grace/2
		left, first := family(processes(), pid, known), len(known) == 0
		if first {
			t = time.Now()
		}
		if len(left) == 0 {
			return
		}
		for _, p := range left {
			if time.Since(t) > Grace {
				syscall.Kill(p.pid, syscall.SIGKILL)
			} else if !known[p] {
				// One that comes later may be cleaning up.
				if known[p] = first || late; known[p] {
					syscall.Kill(p.pid, syscall.SIGTERM)
				}
			}
		}
	}
}

// family returns a command and all that it started, as far as they still run.
// known are those that were found before: they may have lost their parent.
func family(all []process, pid int, known map[id]bool) (out []id) {
	in := map[int]bool{}
	for grown := true; grown; {
		grown = false
		for _, p := range all {
			i := id{p.pid, p.began}
			if _, ok := known[i]; !in[p.pid] && (ok || p.pid == pid || p.group == pid || in[p.parent]) {
				in[p.pid], grown = true, true
				out = append(out, i)
			}
		}
	}
	return out
}

func ps() (out []process) {
	b, _ := exec.Command("ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,time=,lstart=").Output()
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 5 && !strings.HasPrefix(f[3], "Z") {
			out = append(out, process{number(f[0]), number(f[1]), number(f[2]), strings.Join(f[5:], " "), clock(f[4])})
		}
	}
	return out
}

// clock reads a time as ps writes it, such as 1-02:03:04 or 2:03.45.
func clock(s string) time.Duration {
	sum := 0.0
	days, rest, ok := strings.Cut(s, "-")
	if !ok {
		days, rest = "0", s
	}
	for _, f := range strings.Split(rest, ":") {
		n, _ := strconv.ParseFloat(f, 64)
		sum = sum*60 + n
	}
	return time.Duration(number(days))*24*time.Hour + time.Duration(sum*float64(time.Second))
}

func number(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
