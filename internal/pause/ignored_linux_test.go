package pause

import (
	"errors"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const counting = `
#include <signal.h>
#include <stdio.h>
#include <unistd.h>
static void handler(int s) { if (write(1, "came\n", 5)) return; }
int main(void) {
	signal(SIGUSR1, handler);
	puts("ready");
	fflush(stdout);
	for (;;) pause();
}
`

// TestSignalKept checks that a signal isn't lost if hotcraft is killed after a
// thread has stopped for it. The end of the tracer's thread is the same to the
// kernel.
func TestSignalKept(t *testing.T) {
	cmd, out := compile(t, counting)
	pid := cmd.Process.Pid
	out.Scan()
	tr, th := newTracer(pid, 0), &thread{tid: pid}
	done := make(chan error)
	tr.calls <- func() {
		if e := tr.seize(pid, nil); e != 0 {
			done <- e
			return
		}
		syscall.Kill(pid, syscall.SIGUSR1)
		done <- tr.wait(th)
	}
	err := <-done
	tr.Close()
	if errors.Is(err, syscall.EPERM) {
		t.Skip(err)
	} else if err != nil || th.signal != int(syscall.SIGUSR1) {
		t.Fatalf("%v, signal %d", err, th.signal)
	}
	came := make(chan string, 1)
	go func() { out.Scan(); came <- out.Text() }()
	select {
	case s := <-came:
		if s != "came" {
			t.Fatal(strconv.Quote(s))
		}
	case <-time.After(patience()):
		t.Fatal("the signal is lost")
	}
}
