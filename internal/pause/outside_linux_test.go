package pause

import (
	"bufio"
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const waiter = `
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <time.h>
#define FN __attribute__((noinline, noclone)) int

FN before(int n) { volatile char b[200]; b[n] = 1; return b[n] + (int)time(0); }
FN stale(int n) { volatile char b[200]; b[n] = 1; return before(n) + b[n]; }

FN inner(int n) {
	volatile char b[100];
	struct timespec t = {1000, 0};
	b[n] = 1;
	nanosleep(&t, 0);
	return b[n];
}
void handler(int s) { inner(s); }
FN ghost(int n) { volatile char b[200]; b[n] = 1; return before(n) + b[n]; }

#ifdef GUARD
#include <pthread.h>
#include <stdlib.h>
#include <sys/mman.h>
FN deep(int n) { return inner(n) + 1; }
void *thread(void *p) { return (void *)(long)deep(1); }
FN outer(int n) {
	const size_t size = 1 << 20;
	char *p = mmap(0, 2 * size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	for (size_t i = 0; i < size / sizeof(void *); i++) ((void **)(p + size))[i] = (char *)ghost + 8;
	if (madvise(p + size, 4096, 102)) exit(3);
	pthread_attr_t a;
	pthread_t t;
	pthread_attr_init(&a);
	if (pthread_attr_setstack(&a, p, size) || pthread_create(&t, &a, thread, 0)) exit(4);
	return pthread_join(t, 0) + n;
}
#else
FN outer(int n) {
	volatile char b[500];
	b[n] = 2;
	if (SIGNAL) raise(SIGUSR1);
	else inner(n);
	return b[n];
}
#endif
int main() {
	int r = stale(3);
	signal(SIGUSR1, handler);
	printf("%p\n", (void *)outer);
	fflush(stdout);
	return r + outer(4);
}
`

// An optimised program has no frame pointers: only the unwind tables say who
// called a library function that waits.
func TestOutside(t *testing.T) {
	for _, c := range []struct {
		name  string
		flags []string
		sure  bool // that stale, which has ended, is no longer on the stack
	}{
		{"calls", []string{"-DSIGNAL=0"}, true},
		{"a signal handler", []string{"-DSIGNAL=1"}, true},
		{"no unwind tables", []string{"-DSIGNAL=0", "-fno-asynchronous-unwind-tables", "-fno-unwind-tables"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, at := startWaiting(t, c.flags)
			check := func(fn string, since time.Time) error {
				_, err := p.Do(never, func() error { return p.Outside([]Code{at[fn]}, since) })
				if errors.Is(err, ErrUnavailable) {
					t.Skip(err)
				}
				return err
			}
			for _, fn := range []string{"main", "outer", "inner"} {
				began := time.Now()
				var used *InUse
				if err := check(fn, began); !errors.As(err, &used) || used.Name != fn {
					t.Errorf("%s is running, but: %v", fn, err)
				}
				if d := time.Since(began); d < time.Second {
					t.Errorf("%s: gave up after %v", fn, d)
				}
			}
			if c.sure {
				if err := check("stale", time.Now()); err != nil {
					t.Errorf("stale isn't running: %v", err)
				}
			}
		})
	}
}

// glibc 2.42 and later marks the end of a thread's stack in a way that the list
// of mappings doesn't show: two stacks look like one piece of memory.
func TestStackGuard(t *testing.T) {
	flags := []string{"-DGUARD", "-pthread", "-fno-asynchronous-unwind-tables", "-fno-unwind-tables"}
	p, at := startWaiting(t, flags)
	for fn, want := range map[string]bool{"deep": true, "ghost": false} {
		var used *InUse
		_, err := p.Do(never, func() error { return p.Outside([]Code{at[fn]}, time.Time{}) })
		if errors.Is(err, ErrUnavailable) {
			t.Skip(err)
		}
		if errors.As(err, &used) != want || !want && err != nil {
			t.Errorf("%s: %v", fn, err)
		}
	}
}

func TestNoStack(t *testing.T) {
	u := &unwinder{mem: strings.NewReader(""), regions: []region{{span: span{0x1000, 0x2000}}}, tables: map[uint64]span{}}
	for _, sp := range []uint64{0x1000, 0x5000} {
		f := frame{pc: 0x9000, inner: true}
		f.reg[stackReg] = sp
		if c := u.inside(f, []Code{{1, 2, "f"}}, new(budget)); c == nil || c.Name != "an unknown function" {
			t.Errorf("a stack at %#x that can't be read: %v", sp, c)
		}
	}
}

func TestAtTheStart(t *testing.T) {
	p, _ := startWaiting(t, []string{"-DSIGNAL=0"})
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/syscall", p.(*tracer).pid))
	if err != nil {
		t.Skip(err)
	}
	var pc uint64
	f := strings.Fields(string(b))
	fmt.Sscanf(f[len(f)-1], "0x%x", &pc)
	if pc == 0 {
		t.Fatalf("%q", b)
	}
	if runtime.GOARCH == "arm64" {
		pc -= 4 // a thread that is stopped is about to make the call again
	}
	for at, want := range map[uint64]bool{pc: true, pc - 1: true, pc + 1: false} {
		var out error
		n := -1
		_, err := p.Do(never, func() error {
			out = p.Outside([]Code{{at, at + 2, "f"}}, time.Now())
			n, _ = p.Active([][2]uint64{{at, at + 2}}, nil, nil, nil, 0, 0)
			return nil
		})
		if err != nil {
			t.Skip(err)
		}
		if (out != nil) != want || (n == 0) != want {
			t.Errorf("the thread is at %#x: %v and %d for code at %#x", pc, out, n, at)
		}
	}
}

func startWaiting(t *testing.T, flags []string) (Pauser, map[string]Code) {
	t.Helper()
	return startC(t, waiter, flags)
}

// startC starts a program that prints the address of outer when it is ready.
func startC(t *testing.T, code string, flags []string) (Pauser, map[string]Code) {
	t.Helper()
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte(code), 0o644); err != nil {
		t.Fatal(err)
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	if out, err := exec.Command(cc, append(flags, "-O2", "-fomit-frame-pointer", "-o", exe, src)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(exe)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	var addr uint64
	fmt.Sscanf(line, "0x%x", &addr)

	e, err := elf.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	syms, err := e.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]Code{}
	for _, s := range syms {
		if elf.ST_TYPE(s.Info) == elf.STT_FUNC && s.Size > 0 {
			at[s.Name] = Code{s.Value, s.Value + s.Size, s.Name}
		}
	}
	slide := addr - at["outer"].From
	for n, c := range at {
		at[n] = Code{c.From + slide, c.To + slide, n}
	}
	time.Sleep(50 * time.Millisecond)
	p := New(cmd.Process.Pid, 0)
	if p == nil {
		t.Fatal("no pidfd_open")
	}
	t.Cleanup(p.Close)
	return p, at
}
