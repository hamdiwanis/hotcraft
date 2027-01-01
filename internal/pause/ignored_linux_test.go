package pause

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const ignoring = `
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stdatomic.h>
#include <stdio.h>
#include <sys/epoll.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>
static atomic_long early, children;
static void *waits(void *arg) {
	struct epoll_event e;
	for (int ep = epoll_create1(0);;)
		if (epoll_wait(ep, &e, 1, -1) < 0) early++;
	return arg;
}
// With glibc 2.43, fork ends waiting calls even without hotcraft.
static long new_process(void) { return syscall(SYS_clone, SIGCHLD, 0, 0, 0, 0); }
static void *forks(void *arg) {
	for (int n = 0;; usleep(500)) {
		for (; n < 8; n++) if (!new_process()) usleep(1000), _exit(0);
		for (; waitpid(-1, 0, WNOHANG) > 0; n--) children++;
	}
	return arg;
}
int main(int argc, char **argv) {
	pthread_t t;
	char c;
	for (int i = 0; i < 16; i++) pthread_create(&t, 0, waits, 0);
	if (argc > 1) pthread_create(&t, 0, forks, 0);
	puts("ready");
	fflush(stdout);
	while (read(0, &c, 1) < 0);
	printf("%ld\n%ld\n", early, children);
}
`

// TestIgnoredSignals checks that waiting calls don't notice signals that the
// program ignores. The kernel only drops those if nobody traces the thread.
func TestIgnoredSignals(t *testing.T) {
	t.Run("a child ends", func(t *testing.T) { testIgnored(t, "forks") })
	t.Run("a window changes", func(t *testing.T) { testIgnored(t) })
}

func testIgnored(t *testing.T, args ...string) {
	cmd, out, in := compileWith(t, ignoring, args...)
	pid := cmd.Process.Pid
	out.Scan()
	if len(args) == 0 {
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				default:
					syscall.Kill(pid, syscall.SIGWINCH)
					time.Sleep(20 * time.Microsecond)
				}
			}
		}()
		defer func() { close(stop); <-done }()
	}
	p := New(pid, 0)
	defer p.Close()
	for range 300 {
		if _, err := p.Do(never, func() error { return nil }); errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		} else if err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Millisecond)
	}
	io.WriteString(in, "\n")
	out.Scan()
	early := out.Text()
	out.Scan()
	t.Logf("%s children", out.Text())
	if early != "0" {
		t.Errorf("epoll_wait returned early %s times", early)
	}
}

// A thread that stops for such a signal just before hotcraft stops it does so twice.
func TestIgnoredJustBefore(t *testing.T) {
	cmd, out, in := compileWith(t, ignoring)
	pid := cmd.Process.Pid
	out.Scan()
	tr := newTracer(pid, 0)
	defer tr.Close()
	waiting := func(tid int) bool {
		b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/syscall", pid, tid))
		nr, _, _ := strings.Cut(string(b), " ")
		n, err := strconv.ParseUint(nr, 10, 64)
		return err == nil && restartable[n] && state(pid, tid) == "S"
	}
	var err error
	tr.call(func() {
		var tids []int
		if tids, err = tr.tids(); err != nil {
			return
		}
		for _, tid := range tids {
			if tid == pid {
				continue
			}
			for end := time.Now().Add(patience()); !waiting(tid) && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			th := &thread{tid: tid}
			if e := tr.seize(tid, nil); e != 0 {
				err = e
				return
			}
			th.look(pid, tid)
			syscall.Tgkill(pid, tid, syscall.SIGWINCH)
			for end := time.Now().Add(patience()); state(pid, tid) != "t" && time.Now().Before(end); {
				time.Sleep(20 * time.Microsecond)
			}
			ptrace(ptraceInterrupt, tid, 0)
			if err = tr.wait(th); err != nil {
				return
			}
			tr.resume([]*thread{th})
			tr.repeat()
		}
	})
	if errors.Is(err, syscall.EPERM) {
		t.Skip(err)
	} else if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Do(never, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	io.WriteString(in, "\n")
	out.Scan()
	if early := out.Text(); early != "0" {
		t.Errorf("epoll_wait returned early %s times", early)
	}
}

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
