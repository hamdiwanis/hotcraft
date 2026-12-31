package pause

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const execs = `
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/syscall.h>
#include <unistd.h>
static void *works(void *arg) {
	for (;;) usleep(100);
	return arg;
}
static void *again(void *arg) {
	printf("%d\n", (int)syscall(SYS_gettid));
	fflush(stdout);
	if (strcmp(arg, "often")) getchar();
	else usleep(2000);
	execl("/proc/self/exe", "again", arg, (char *)0);
	return arg;
}
int main(int argc, char **argv) {
	pthread_t t;
	for (int i = 0; i < 8; i++) pthread_create(&t, 0, works, 0);
	pthread_create(&t, 0, again, argc > 1 ? argv[1] : "asked");
	for (;;) pause();
}
`

// TestExecDuringStop lets the program replace itself when some of its threads
// are stopped. The kernel lets hcc and the program wait for each other then.
func TestExecDuringStop(t *testing.T) {
	cmd, out, in := compileWith(t, execs, "asked")
	out.Scan()
	execing := num(out.Text())
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	done := make(chan error, 1)
	p.calls <- func() {
		tids, _ := p.tids()
		all := []*thread{{tid: tids[1]}, {tid: tids[2]}}
		for _, th := range all {
			p.seize(th.tid, nil)
			ptrace(ptraceInterrupt, th.tid, 0)
			if err := p.wait(th); err != nil {
				done <- err
				return
			}
		}
		io.WriteString(in, "\n")
		for s := ""; s != "D"; s = state(p.pid, execing) { // it waits for the end of the two
			time.Sleep(time.Millisecond)
		}
		go runtime.GC() // it needs all other threads of hcc
		p.seize(execing, all)
		p.resume(all)
		if !p.over {
			done <- errors.New("the stopped threads have ended, but nobody noticed")
		}
		close(done)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(patience()):
		cmd.Process.Kill()
		t.Fatal("the program can't replace itself")
	}
	if !out.Scan() {
		t.Fatal("no new program")
	}
	for end := time.Now().Add(patience()); traced(t, cmd.Process.Pid); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("hcc keeps the new program's thread")
		}
	}
	q := newTracer(cmd.Process.Pid, execing)
	defer q.Close()
	if _, err := q.Do(never, func() error { return nil }); !errors.Is(err, ErrGone) {
		t.Errorf("the thread that stayed out has gone with the old program, but: %v", err)
	}
}

// TestCollect looks for ended threads while others have just stopped, which
// nobody has noticed yet.
func TestCollect(t *testing.T) {
	cmd, out := compile(t, execs, "asked")
	out.Scan()
	p := newTracer(cmd.Process.Pid, 0)
	defer p.Close()
	done := make(chan error)
	p.calls <- func() {
		tids, _ := p.tids()
		th := &thread{tid: tids[1]}
		p.seize(th.tid, nil)
		ptrace(ptraceInterrupt, th.tid, 0)
		for state(p.pid, th.tid) != "t" {
			time.Sleep(time.Millisecond)
		}
		p.collect([]*thread{th})
		if th.gone || p.over {
			done <- errors.New("a stopped thread counts as ended")
			return
		}
		err := p.wait(th)
		p.resume([]*thread{th})
		done <- err
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func traced(t *testing.T, pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatal(err)
	}
	return !strings.Contains(string(b), "\nTracerPid:\t0\n")
}

// TestExecOften pauses a program that replaces itself all the time.
func TestExecOften(t *testing.T) {
	for _, cpus := range []int{runtime.GOMAXPROCS(0), 1} {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(cpus))
		cmd, out, _ := compileWith(t, execs, "often")
		p := newTracer(cmd.Process.Pid, 0)
		said := make(chan bool)
		go func() {
			for out.Scan() {
				said <- true
			}
		}()
		n, gone := 0, 0
		end := time.After(time.Second)
		over := false
		for !over {
			back := make(chan error, 1)
			go func() {
				_, err := p.Do(never, func() error { return nil })
				back <- err
			}()
			late := time.After(patience())
			for waits := true; waits; {
				select {
				case err := <-back:
					waits = false
					if errors.Is(err, ErrGone) {
						gone++
					} else if err != nil && !errors.Is(err, errAgain) {
						t.Fatal(err)
					}
					n++
				case <-said:
				case <-late:
					syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
					t.Fatalf("pause %d never ended", n)
				}
			}
			select {
			case <-end:
				over = true
			default:
			}
		}
		for range 3 {
			select {
			case <-said:
			case <-time.After(patience()):
				t.Fatalf("the program stands still after %d pauses", n)
			}
		}
		t.Logf("%d pauses, %d during an exec", n, gone)
		p.Close()
		cmd.Process.Kill()
	}
}

// TestListDuringExec lists the threads of a program that replaces itself all
// the time. It never ends.
func TestListDuringExec(t *testing.T) {
	cmd, out := compile(t, execs, "often")
	go func() {
		for out.Scan() {
		}
	}()
	p := &tracer{pid: cmd.Process.Pid}
	n, empty := 0, 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); n++ {
		if _, err := p.tids(); errors.Is(err, errAgain) {
			empty++
		} else if err != nil {
			t.Fatalf("list %d: %v", n, err)
		}
	}
	t.Logf("%d lists, %d empty", n, empty)
}
