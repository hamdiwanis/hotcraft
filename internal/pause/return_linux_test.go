package pause

import (
	"errors"
	"os"
	"reflect"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const parked = `
#define _GNU_SOURCE
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/mman.h>
#include <time.h>
#include <ucontext.h>
#include <unistd.h>
#define FN __attribute__((noinline, noclone)) int

FN ghost(void) { return getpid(); }
static void stay(void) {
	for (struct timespec t = {1000, 0};;) nanosleep(&t, 0);
}
static void second(int s) { stay(); }
static void first(int s) {
	raise(SIGUSR2);
	getpid();
}
FN outer(void) {
	if (HANDLERS) raise(HANDLERS == 1 ? SIGUSR2 : SIGUSR1);
	else stay();
	return getpid();
}
static void *run(void *p) {
	if (p) sigaltstack(&(stack_t){.ss_sp = p, .ss_size = 1 << 16}, 0);
	outer();
	return 0;
}
static void context(void) { run(0); }
int main(void) {
	char *p = mmap(0, SIZE, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
	if (p == MAP_FAILED) exit(3);
	/* what lies around above the signal stack isn't part of it */
	for (size_t i = 0; i < 512; i++) ((void **)(p + (1 << 16)))[i] = (char *)ghost + 2;
	sigaction(SIGUSR1, &(struct sigaction){.sa_handler = first}, 0);
	sigaction(SIGUSR2, &(struct sigaction){.sa_handler = second, .sa_flags = SA_ONSTACK}, 0);
	pthread_attr_t a;
	pthread_t t;
	pthread_attr_init(&a);
	pthread_attr_setstack(&a, p + (1 << 20), 1 << 20);
	printf("%p\n", (void *)outer);
	fflush(stdout);
	if (CONTEXT) {
		static ucontext_t c;
		getcontext(&c);
		c.uc_stack.ss_sp = p + (1 << 20);
		c.uc_stack.ss_size = 1 << 20;
		makecontext(&c, context, 0);
		setcontext(&c);
	}
	pthread_create(&t, &a, run, HANDLERS ? p : 0);
	pthread_join(t, 0);
}
`

var untabled = []string{"-fno-asynchronous-unwind-tables", "-fno-unwind-tables"}

// A handler can have a thread elsewhere, on another stack, and a second handler
// can have interrupted the first.
func TestReturnsFromHandler(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("no thread comes back into the middle of a jump")
	}
	for handlers, name := range []string{"none", "one", "two"} {
		for size, where := range map[string]string{"(4u<<20)": "small", "(3ul<<30)": "large"} {
			t.Run(name+"/"+where, func(t *testing.T) {
				p, at := startC(t, parked, append([]string{"-pthread", "-DCONTEXT=0", "-DSIZE=" + size, "-DHANDLERS=" + string(rune('0'+handlers))}, untabled...))
				in := func(name string) Busy {
					return func(pc, _ uint64) bool { return pc > at[name].From && pc <= at[name].To }
				}
				nothing := func() error { return nil }
				if _, err := p.Do(in("outer"), nothing); errors.Is(err, ErrUnavailable) {
					t.Skip(err)
				} else if !errors.Is(err, errStays) {
					t.Errorf("a thread comes back to outer, but: %v", err)
				}
				if _, err := p.Do(in("ghost"), nothing); err != nil {
					t.Errorf("no thread comes back to ghost, but: %v", err)
				}
			})
		}
	}
}

// The program stands still for as long as the stacks are read.
func TestStackInLargeMemory(t *testing.T) {
	for _, c := range []struct {
		name    string
		context string
		flags   []string
		sure    bool // where the stack ends, or that nothing comes back
		active  bool
	}{
		{"of a thread", "-DCONTEXT=0", untabled, true, true},
		{"of a coroutine", "-DCONTEXT=1", nil, true, false},
		{"unknown", "-DCONTEXT=1", untabled, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, at := startC(t, parked, append([]string{"-pthread", "-DSIZE=(3ul<<30)", "-DHANDLERS=0", c.context}, c.flags...))
			ghost := [][2]uint64{{at["ghost"].From, at["ghost"].To}}
			var n int
			var out error
			best := time.Hour
			for range 5 {
				d, err := p.Do(nil, func() error {
					n, _ = p.Active(ghost, nil, nil, nil, 0, 0)
					out = p.Outside([]Code{at["ghost"]}, time.Time{})
					return nil
				})
				if errors.Is(err, ErrUnavailable) {
					t.Skip(err)
				} else if err != nil {
					t.Fatal(err)
				}
				best = min(best, d)
			}
			if best > time.Second {
				t.Errorf("the program stood still for %v", best)
			}
			if known := n < 0; known != c.active || n > 0 && n != len(ghost) {
				t.Errorf("active: %d", n)
			}
			if (out == nil) != c.sure {
				t.Errorf("outside: %v", out)
			}
			if runtime.GOARCH != "amd64" {
				return
			}
			d, err := p.Do(func(pc, _ uint64) bool { return pc > at["ghost"].From && pc < at["ghost"].To }, func() error { return nil })
			if c.sure && err != nil || !c.sure && !errors.Is(err, errHidden) {
				t.Errorf("after %v: %v", d, err)
			}
		})
	}
}

func TestStackBegins(t *testing.T) {
	page := os.Getpagesize()
	b, err := syscall.Mmap(-1, 0, 6*page, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Munmap(b)
	at := func(i int) uint64 { return uint64(uintptr(unsafe.Pointer(&b[0]))) + uint64(i*page) }
	syscall.Mprotect(b[:page], syscall.PROT_NONE)
	syscall.Mprotect(b[2*page:4*page], syscall.PROT_NONE) // a guard
	mem, _ := os.Open("/proc/self/mem")
	defer mem.Close()
	// Part of a stack can be locked.
	if err := syscall.Mlock(b[5*page:]); err != nil {
		t.Skip(err)
	}
	regions, _, _, _ := maps(os.Getpid(), nil)
	u := &unwinder{mem: mem, regions: regions}
	_, i := u.stack(at(4))
	if got := u.top(i, at(6)-16); got < at(6) {
		t.Errorf("the stack ends at %#x, want %#x", got, at(6))
	}
	if got := u.top(i, 0); got != at(5) {
		t.Errorf("without a thread's data, it ends at %#x, want %#x", got, at(5))
	}
	for sp, want := range map[uint64]uint64{at(1) + 8: at(1) + 8, at(4) + 8: at(4) + 8, at(4) - 8: at(4), at(2) + 8: at(4)} {
		if got, i := u.stack(sp); i < 0 || got != want {
			t.Errorf("the stack at %#x begins at %#x (%d), want %#x", sp, got, i, want)
		}
	}
	i = slices.IndexFunc(regions, func(r region) bool { return r.path == "[stack]" })
	if i < 1 || regions[i-1].to == regions[i].from {
		t.Skip("no gap below the main thread's stack")
	}
	if got, n := u.stack(regions[i].from - 8); n != i || got != regions[i].from {
		t.Errorf("the main thread's stack begins at %#x (%d), want %#x", got, n, regions[i].from)
	}
	if _, n := u.stack(8); n >= 0 {
		t.Errorf("there is a stack at 8, in %+v", regions[n])
	}
}

func TestReturnsUnknown(t *testing.T) {
	var f frame
	f.reg[stackReg] = 0x1000
	if err := (&tracer{pid: os.Getpid()}).returns([]frame{f}, func(_, _ uint64) bool { return false }); !errors.Is(err, errHidden) {
		t.Errorf("a stack that can't be read: %v", err)
	}
}

// Old flags on a stack can lie next to a number that is the same as what the kernel puts
// there for a signal.
func TestReturnsNoSignal(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("no thread comes back into the middle of a jump")
	}
	page := os.Getpagesize()
	b, err := syscall.Mmap(-1, 0, 3*page, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_PRIVATE|syscall.MAP_ANON)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Munmap(b)
	syscall.Mprotect(b[:page], syscall.PROT_NONE)
	syscall.Mprotect(b[2*page:], syscall.PROT_NONE)
	stack := unsafe.Slice((*uint64)(unsafe.Pointer(&b[page])), page/8)
	sp := uint64(uintptr(unsafe.Pointer(&stack[0])))
	code := uint64(reflect.ValueOf(TestReturnsNoSignal).Pointer())
	for _, c := range []struct {
		name         string
		back, before uint64 // where the handler returns to, and the stack before the signal
		sure         bool
	}{
		{"flags", 0, 0, true},
		{"a signal", code, sp, true},
		{"a signal on a stack that isn't there", code, 0, false},
	} {
		stack[100-24], stack[100-3], stack[100-1], stack[100] = c.back, c.before, 0x286, 0x33
		var f frame
		f.reg[stackReg] = sp
		if err := (&tracer{pid: os.Getpid()}).returns([]frame{f}, never); c.sure != (err == nil) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
