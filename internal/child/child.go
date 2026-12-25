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

// Run is like cmd.Run, but when ctx ends, so does the command, and Run returns
// the cause. The command is asked first: compilers and build tools delete what
// is half made then.
func Run(ctx context.Context, cmd *exec.Cmd) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	cmd.WaitDelay = Grace // for a server that it leaves behind
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if errors.Is(err, exec.ErrWaitDelay) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	stop(cmd.Process.Pid)
	cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(Grace): // it waits in the kernel
	}
	return context.Cause(ctx)
}

func Output(ctx context.Context, cmd *exec.Cmd) (string, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := Run(ctx, cmd)
	if ctx.Err() != nil && err != nil {
		return "", err // it may still write
	}
	return out.String(), err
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
}

// id stays with a process. Its pid can be another one's later.
type id struct {
	pid   int
	began string
}

func stop(pid int) {
	asked := map[id]bool{}
	for t := time.Now(); time.Since(t) < 2*Grace; time.Sleep(10 * time.Millisecond) {
		left := family(processes(), pid, asked)
		if len(left) == 0 {
			return
		}
		for _, p := range left {
			if time.Since(t) > Grace {
				syscall.Kill(p.pid, syscall.SIGKILL)
			} else if !asked[p] {
				asked[p] = true
				syscall.Kill(p.pid, syscall.SIGTERM)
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
			if !in[p.pid] && (p.pid == pid || p.group == pid || in[p.parent] || known[i]) {
				in[p.pid], grown = true, true
				out = append(out, i)
			}
		}
	}
	return out
}

func ps() (out []process) {
	b, _ := exec.Command("ps", "-A", "-o", "pid=,ppid=,pgid=,stat=,lstart=").Output()
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) > 4 && !strings.HasPrefix(f[3], "Z") {
			out = append(out, process{number(f[0]), number(f[1]), number(f[2]), strings.Join(f[4:], " ")})
		}
	}
	return out
}

func number(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
