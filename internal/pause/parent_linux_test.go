package pause

import (
	"os"
	"runtime"
	"syscall"
	"testing"
)

const orphan = `
#include <signal.h>
#include <stdio.h>
#include <sys/prctl.h>
#include <unistd.h>
int main(void) {
	prctl(PR_SET_PDEATHSIG, SIGTERM);
	puts("ready");
	fflush(stdout);
	for (;;) pause();
}
`

// TestParentLives pauses a program often, from the thread that started it at
// first. The kernel sends the program a signal when that thread ends.
func TestParentLives(t *testing.T) {
	p := &tracer{main: os.Getpid(), calls: make(chan func()), child: true}
	defer p.Close()
	parent := make(chan int)
	go func() {
		defer close(parent)
		runtime.LockOSThread()
		cmd, out := compile(t, orphan)
		out.Scan()
		p.pid = cmd.Process.Pid
		parent <- syscall.Gettid()
		p.run(0)
		runtime.UnlockOSThread()
	}()
	tid := <-parent
	if tid == 0 {
		t.FailNow()
	}
	for n := range 100 {
		if _, err := p.Do(never, func() error { return nil }); err != nil {
			t.Fatalf("pause %d: %v", n, err)
		}
	}
	if ended(p.main, tid) {
		t.Error("the thread that started the program has ended")
	}
	if ended(p.pid, p.pid) {
		t.Error("the program has ended")
	}
}
