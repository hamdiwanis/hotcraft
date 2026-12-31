package pause

import (
	"errors"
	"slices"
	"testing"
	"time"
)

const storm = `
#include <pthread.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>
static pthread_attr_t own;
static void *none(void *arg) { return arg; }
static void *little(void *arg) {
	struct timespec t = {0, 3000000};
	nanosleep(&t, 0);
	return arg;
}
static void *starts(void *arg) {
	pthread_t t;
	for (int i = 0; i < 3; i++) pthread_create(&t, &own, none, 0);
	pthread_create(&t, &own, little, 0);
	while (pthread_create(&t, &own, starts, 0));
	return arg;
}
int main(void) {
	pthread_t t;
	pthread_attr_init(&own);
	pthread_attr_setdetachstate(&own, PTHREAD_CREATE_DETACHED);
	pthread_attr_setstacksize(&own, 16384);
	for (int i = 0; i < 8; i++) pthread_create(&t, &own, starts, 0);
	puts("");
	fflush(stdout);
	for (;;) pause();
}
`

// TestStorm pauses a program whose threads start and end all the time. The
// kernel's list of them is often incomplete then.
func TestStorm(t *testing.T) {
	t.Run("quick kernel", testStorm)
	t.Run("slow kernel", func(t *testing.T) {
		defer func(d time.Duration) { stuck = d }(stuck)
		stuck = 0
		testStorm(t)
	})
}

func testStorm(t *testing.T) {
	cmd, out := compile(t, storm)
	out.Scan()
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	n, busy := 0, 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); n++ {
		_, err := p.Do(never, func() error {
			tids, err := p.tids()
			for _, tid := range tids {
				if !slices.ContainsFunc(p.now, func(th *thread) bool { return th.tid == tid && !th.gone }) && !ended(p.pid, tid) {
					t.Errorf("pause %d: thread %d is in state %s", n, tid, state(p.pid, tid))
				}
			}
			return err
		})
		if errors.Is(err, errAgain) {
			busy++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d pauses, %d too slow", n, busy)
}

func TestComplete(t *testing.T) {
	cmd, out := compile(t, execs, "asked")
	out.Scan()
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	tids, err := p.tids()
	if err != nil {
		t.Fatal(err)
	}
	stopped := map[int]bool{}
	for _, tid := range tids {
		stopped[tid] = true
	}
	const none = 1 << 30
	for _, c := range []struct {
		what string
		tids []int
		want bool
	}{
		{"all", tids, true},
		{"one missing", tids[1:], false},
		{"one that ended, and one missing", append([]int{none}, tids[1:]...), false},
	} {
		if is := p.complete(c.tids, stopped); is != c.want {
			t.Errorf("%s: complete is %v", c.what, is)
		}
	}
	delete(stopped, tids[1])
	if p.complete(tids, stopped) {
		t.Error("one that runs: complete is true")
	}
}

const starter = `
#include <pthread.h>
#include <stdio.h>
#include <sys/wait.h>
#include <unistd.h>
static void *starts(void *arg) {
	puts("");
	fflush(stdout);
	pid_t pid = vfork();
	if (!pid) {
		sleep(3);
		_exit(0);
	}
	waitpid(pid, 0, 0);
	puts("");
	fflush(stdout);
	return arg;
}
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, starts, 0);
	for (;;) pause();
}
`

// TestSlowStart pauses a program while a thread waits for a new process, which
// it can't be stopped in. The others don't have to wait as well.
func TestSlowStart(t *testing.T) {
	cmd, out := compile(t, starter)
	out.Scan()
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	tids, _ := p.tids()
	for state(p.pid, tids[1]) != "D" {
		time.Sleep(time.Millisecond)
	}
	tries := make(chan time.Duration, 1)
	p.calls <- func() {
		start := time.Now()
		if _, err := p.do(never, func() error { return nil }); err != errWaits {
			t.Errorf("it stopped although a thread waits: %v", err)
		}
		tries <- time.Since(start)
	}
	if d := <-tries; d > 500*time.Millisecond {
		t.Errorf("the program stood still for %v", d)
	}
	out.Scan() // the new process has ended
	if _, err := p.Do(never, func() error { return nil }); err != nil {
		t.Error(err)
	}
}
