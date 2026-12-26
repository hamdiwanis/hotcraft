package e2e

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// signals reports whether hotcraft had to pause threads with signals, which
// has side effects.
func (a *app) signals() bool {
	a.t.Helper()
	log := strings.Join(a.snapshot(&a.log), "\n")
	used := strings.Contains(log, "pausing threads with signals") || strings.Contains(log, "blocks signals")
	checkPtrace(a.t, used)
	return used
}

// checkPtrace fails where ptrace must work: without this, tests would pass
// by quietly using signals.
func checkPtrace(t *testing.T, signals bool) {
	t.Helper()
	if signals && os.Getenv("HOTCRAFT_WANT") == "ptrace" {
		t.Error("threads were paused with signals instead of ptrace")
	}
}

// checkStuck checks that no signal was handled without waking the thread that
// waited for it in epoll_pwait.
func checkStuck(t *testing.T, st state) {
	t.Helper()
	switch {
	case runtime.GOOS != "linux":
	case st["acks"] == "0" && os.Getenv("CI") == "":
		// Rosetta returns EINTR there but never runs the handler, with or
		// without hotcraft.
		t.Log("not checked: epoll_pwait doesn't deliver signals on this machine")
	case st["acks"] == "0" || st["stuck"] != "0":
		t.Errorf("acks=%s stuck=%s, want some and 0", st["acks"], st["stuck"])
	}
}

// TestWaiting patches a program whose threads wait in system calls, take
// signals, and start and end all the time. It must not notice.
func TestWaiting(t *testing.T) {
	a := startProgram(t, "blocked")
	for i := 1; i <= 20; i++ {
		a.patched(a.edit("blocked.c", fmt.Sprintf("return %d; }\n\nstatic double", i), fmt.Sprintf("return %d; }\n\nstatic double", i+1)), "value")
	}
	st := a.next()
	a.want(st, "value", "21", "lost", "0", "read", "0", "sem", "0")
	checkStuck(t, st)
	if a.signals() {
		t.Logf("with signals, calls return early: %v", st)
		return
	}
	a.want(st, "poll", "0", "select", "0", "sleep", "0", "recv", "0", "epoll", "0", "sigwait", "0", "semop", "0", "early", "0")
	if runtime.GOOS == "linux" && st.num("sent") < 100 {
		t.Errorf("only %s signals sent", st["sent"])
	}
}

// TestEndedMainThread patches a program whose main thread is over. Linux
// still lists that thread, but it can't stop any more.
func TestEndedMainThread(t *testing.T) {
	a := startProgram(t, "blocked", "0", "x")
	a.patched(a.edit("blocked.c", "return 1; }\n\nstatic double", "return 2; }\n\nstatic double"), "value")
	st := a.next()
	a.want(st, "value", "2")
	if !a.signals() {
		a.want(st, "poll", "0", "select", "0", "recv", "0", "epoll", "0", "sigwait", "0", "semop", "0")
	}
}

// TestExitStatus patches a program until it ends on its own. hotcraft must
// see it end, and pass on its exit status.
func TestExitStatus(t *testing.T) {
	a := startProgram(t, "blocked", "60")
	for i := 1; ; i++ {
		if len(a.done) > 0 {
			break
		}
		a.tryEdit("blocked.c", fmt.Sprintf("return %d; }\n\nstatic double", i), fmt.Sprintf("return %d; }\n\nstatic double", i+1))
	}
	err := <-a.done
	a.done <- err
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 7 {
		t.Errorf("hotcraft ended with %v, want exit status 7", err)
	}
}

// TestInterrupt checks that Ctrl-C still ends the program: it must not
// inherit hotcraft's own handling of it.
func TestInterrupt(t *testing.T) {
	t.Parallel()
	for _, patched := range []bool{false, true} {
		a := start(t)
		if patched {
			a.patched(a.edit("main.cpp", `return "v1"`, `return "v2"`), "label()")
		}
		pid := a.next().num("pid")
		if err := syscall.Kill(pid, syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		a.ends(130)
		said := strings.Join(a.snapshot(&a.log), "\n")
		if strings.Contains(said, "✗") || strings.Contains(said, "app on disk is still the old build") != patched {
			t.Errorf("patched is %v: %s", patched, said)
		}
	}
}
