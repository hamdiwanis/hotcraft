package pause

import (
	"errors"
	"os"
	"strconv"
	"testing"
	"time"
)

const headless = `
#include <pthread.h>
#include <stdio.h>
#include <sys/syscall.h>
#include <unistd.h>
static void *sleeper(void *p) {
	printf("%p\n", (void *)sleeper);
	fflush(stdout);
	for (;;) pause();
	return p;
}
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, sleeper, 0);
	pthread_create(&t, 0, sleeper, 0);
	pthread_exit(0);
}
`

// TestWithoutMain looks at a program whose main thread is over: Linux shows its
// memory only through the other threads.
func TestWithoutMain(t *testing.T) {
	cmd, out := compile(t, headless)
	pid := cmd.Process.Pid
	out.Scan()
	out.Scan()
	at, _ := strconv.ParseUint(out.Text(), 0, 64)
	for end := time.Now().Add(patience()); !MainEnded(pid); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the main thread doesn't end")
		}
	}
	for _, name := range []string{"mem", "maps", "environ", "root/"} {
		f, err := os.Open(Proc(pid, name))
		if err != nil {
			t.Error(err)
			continue
		}
		f.Close()
	}
	p := New(pid, 0)
	defer p.Close()
	stacks, err := p.Stacks(nil)
	if err != nil || len(stacks) != 2 {
		t.Fatalf("%d stacks, %v", len(stacks), err)
	}
	for _, s := range stacks {
		if s.Lost || len(s.At) != 1 {
			t.Errorf("a stack: %+v", s)
		}
	}
	if threads, err := p.Threads(); err != nil || len(threads) != 2 {
		t.Errorf("%d threads, %v", len(threads), err)
	}
	nowhere := func(pc, at uint64) bool { return false }
	_, err = p.Do(nowhere, func() error {
		if n, _ := p.Active([][2]uint64{{at, at + 100}}, nil, nil, nil, 0, 0); n != 0 {
			t.Errorf("active: %d", n)
		}
		return p.Outside([]Code{{From: at, To: at + 100}}, time.Time{})
	})
	if !errors.As(err, new(*InUse)) {
		t.Errorf("outside a function that runs: %v", err)
	}
	if is, sure := Shares(pid, pid); !is || !sure {
		t.Errorf("shares its own memory: %v, certain: %v", is, sure)
	}
}
