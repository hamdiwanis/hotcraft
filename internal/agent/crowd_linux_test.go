package agent

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const crowd = `
#include <pthread.h>
#include <stdlib.h>
#include <unistd.h>
volatile int ready;
static void *rest(void *p) { for (;;) pause(); }
int main(void) {
	pthread_attr_t small;
	pthread_attr_init(&small);
	pthread_attr_setstacksize(&small, 64 << 10);
	for (int i = atoi(getenv("CROWD")); i--;) {
		pthread_t t;
		if (pthread_create(&t, &small, rest, 0)) return 1;
	}
	ready = 1;
	rest(0);
}
`

// variables starts a program and returns where some of its variables are.
func variables(t *testing.T, text string, names []string, env ...string) (c *Conn, at []uint64) {
	t.Helper()
	c, exe, _ := start(t, door(t), text, []string{"-pthread"}, env...)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		at = append(at, im.Globals[n].Addr+c.Slide)
	}
	return c, at
}

// Whether hcc stops the threads or the agent does: all of them, or none.
func TestManyThreads(t *testing.T) {
	for _, n := range []int{4000, 4200} {
		c, at := variables(t, crowd, []string{"ready"}, fmt.Sprintf("CROWD=%d", n))
		for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
			if b, err := c.Read(at[0], 4); err != nil || time.Now().After(end) {
				t.Skipf("no %d threads here: %v", n, err)
			} else if b[0] != 0 {
				break
			}
		}
		code := []byte{0, 0, 0, 0}
		if err := c.Write(c.FirstPool, code, true); err != nil {
			t.Fatal(err)
		}
		var why string
		tid, err := c.Thread()
		if err != nil {
			t.Fatal(err)
		}
		for i, p := range []pause.Pauser{nil, pause.New(int(c.PID), tid)} {
			refuses := p == nil && n > 4096
			var stacks []pause.Stack
			if p == nil {
				stacks, err = c.Stacks(nil, nil)
			} else {
				stacks, err = p.Stacks(nil)
			}
			if errors.Is(err, pause.ErrUnavailable) {
				t.Log(err)
				continue
			}
			check := func(err error) {
				t.Helper()
				if (err != nil) != refuses || refuses && !strings.Contains(err.Error(), "more than 4096 threads") {
					t.Errorf("%d threads, by the agent %v: %v", n, p == nil, err)
				}
			}
			if check(err); !refuses && len(stacks) != n+1 {
				t.Errorf("%d of %d threads", len(stacks), n+1)
			}
			begun := time.Now()
			took, err := c.Redirect(Code{Back: [][2]uint64{{c.FirstPool, 4<<56 | uint64(i+1)}}}, 5, p, &why, nil)
			check(err)
			b, rerr := c.Read(c.FirstPool, uint64(len(code)))
			if rerr != nil || (int(b[0]) == i+1) == refuses {
				t.Errorf("%d threads: % x, %v", n, b, rerr)
			}
			t.Logf("%d threads, by the agent %v: stopped for %v of %v", n, p == nil, took, time.Since(begun))
		}
	}
}

// The system may refuse to send a signal.
func TestNoSignalsLeft(t *testing.T) {
	c, at := variables(t, `
#include <pthread.h>
#include <sys/resource.h>
#include <unistd.h>
volatile int ready;
static void *rest(void *p) { for (;;) pause(); }
__attribute__((constructor)) static void limit(void) { setrlimit(RLIMIT_SIGPENDING, &(struct rlimit){0, 0}); }
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, rest, 0);
	ready = 1;
	rest(0);
}
`, []string{"ready"})
	for b := []byte{0}; b[0] == 0; time.Sleep(time.Millisecond) {
		var err error
		if b, err = c.Read(at[0], 4); err != nil {
			t.Fatal(err)
		}
	}
	if stacks, err := c.Stacks(nil, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("%d threads, %v", len(stacks), err)
	}
}

const breeding = `
#include <pthread.h>
#include <stdlib.h>
#include <unistd.h>
static pthread_attr_t small;
static int count;
static void begin(void *(*run)(void *)) {
	pthread_t t;
	while (count > 32) usleep(100);
	__atomic_fetch_add(&count, 1, __ATOMIC_SEQ_CST);
	while (pthread_create(&t, &small, run, 0)) usleep(100);
}
static void *once(void *p) {
	__atomic_fetch_sub(&count, 1, __ATOMIC_SEQ_CST);
	return p;
}
static void *sleeps(void *p) {
	usleep(3000);
	return once(p);
}
static void *breeds(void *p) {
	for (int i = 0; i < 3; i++) begin(once);
	begin(sleeps);
	begin(breeds);
	return once(p);
}
int main(void) {
	pthread_attr_init(&small);
	pthread_attr_setdetachstate(&small, PTHREAD_CREATE_DETACHED);
	pthread_attr_setstacksize(&small, 64 << 10);
	for (int i = 0; i < 8; i++) begin(breeds);
	if (getenv("ENDS")) pthread_exit(0);
	for (;;) pause();
}
`

// Threads that start and end while the others are being stopped stand still too.
func TestStopsNewThreads(t *testing.T) {
	words := 19
	if runtime.GOARCH == "arm64" {
		words = 35
	}
	for _, env := range []string{"STAYS=1", "ENDS=1"} {
		c, _ := variables(t, breeding, nil, env)
		me, err := c.Thread()
		if err != nil {
			t.Fatal(err)
		}
		for i := range 300 {
			b, err := c.request(opStacks, nil)
			if err != nil {
				t.Fatalf("stop %d: %v", i, err)
			}
			stands := map[int]bool{me: true}
			for regs := range slices.Chunk(registers(b), words) {
				stands[int(regs[0])] = true
			}
			tasks, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*", c.PID))
			for _, task := range tasks {
				tid, _ := strconv.Atoi(filepath.Base(task))
				if stat, _ := os.ReadFile(task + "/stat"); !stands[tid] && !strings.Contains(string(stat), ") Z ") {
					t.Errorf("stop %d missed a thread: %s", i, stat)
				}
			}
			if _, err := c.request(opThaw, nil); err != nil {
				t.Fatal(err)
			}
			time.Sleep(200 * time.Microsecond)
		}
	}
}

const quiet = `
#include <pthread.h>
#include <signal.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>
volatile int early, ready;
#ifdef __x86_64__
__asm__(".text\n.globl certain, unsure\ncertain: xor %eax, %eax\nsyscall\nret\nunsure: xor %eax, %eax\nnop\nnop\nsyscall\nret\n");
void certain(int, void *, long), unsure(int, void *, long);
#else
void certain(int f, void *b, long n) { (void)!read(f, b, n); }
#define unsure certain
#endif
void (*volatile place)(int, void *, long) = certain;
static void *other(void *p) {
	sigset_t all;
	memset(&all, 255, sizeof all); // sigfillset leaves out what stops a thread
	int end[2];
	char c;
	if (pipe(end)) return 0;
	ready++;
	if (!strcmp(p, "blocks")) syscall(SYS_rt_sigprocmask, SIG_BLOCK, &all, 0, 8);
	if (!strcmp(p, "vfork") && !vfork()) {
		prctl(PR_SET_PDEATHSIG, SIGKILL);
		for (;;) pause();
	}
	for (;;) place(end[0], &c, 1);
}
int main(void) {
	char *how = getenv("HOW");
	if (!strcmp(how, "unsure")) place = unsure;
	pthread_t t;
	pthread_create(&t, 0, other, how);
	struct epoll_event e;
	int f = epoll_create1(0);
	for (ready++;; early++) epoll_wait(f, &e, 1, -1);
}
`

// Calls such as epoll_wait return early if a thread gets a signal, so none does
// for a stop that can't succeed.
func TestRefusedQuietly(t *testing.T) {
	for _, k := range []struct {
		how, why string
		most     uint32
	}{
		{"blocks", "blocks signals", 0},
		{"vfork", "shares the program's memory", 0},
		{"certain", "stayed at the start of a function", 0},
		{"unsure", "stayed at the start of a function", 100},
	} {
		t.Run(k.how, func(t *testing.T) {
			if runtime.GOARCH != "amd64" && k.why[0] == 's' {
				t.Skip("a jump is one instruction")
			}
			t.Parallel()
			c, at := variables(t, quiet, []string{"early", "ready", "place"}, "HOW="+k.how)
			read := func(i int, n uint64) []byte {
				b, err := c.Read(at[i], n)
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			for end := time.Now().Add(time.Minute); read(1, 4)[0] < 2; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the program isn't ready")
				}
			}
			time.Sleep(100 * time.Millisecond)
			place := le.Uint64(read(2, 8))
			var why string
			_, err := c.Redirect(Code{Jumps: [][2]uint64{{place, c.FirstPool}}}, 5, nil, &why, nil)
			if err == nil || !strings.Contains(err.Error(), k.why) {
				t.Error(err)
			}
			if k.how == "vfork" { // hcc may have found its child, so ask the agent too
				if _, err := c.request(opCommit, nil); err == nil || !strings.Contains(err.Error(), "didn't stop in time") {
					t.Error(err)
				}
			}
			if n := le.Uint32(read(0, 4)); n > k.most {
				t.Errorf("%d calls returned early", n)
			}
		})
	}
}

const fibers = `
#include <pthread.h>
#include <signal.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <ucontext.h>
#include <unistd.h>
volatile unsigned rounds;
static char *how;
static ucontext_t own, fiber;
static char alt[64 << 10];
static void run(void) {
	int size = 2 * getpagesize() - 2200;
	volatile char used[size];
	if (!strcmp(how, "waits")) for (rounds = 1;;) pause();
	for (;; rounds++) memset((char *)used, 1, size);
}
static void *begin(void *p) {
	int page = getpagesize();
	char *s = mmap(0, 3 * page, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	mprotect(s, page, PROT_NONE);
	if (!strcmp(how, "thread")) sigaltstack(&(stack_t){.ss_sp = alt, .ss_size = sizeof alt}, 0);
	getcontext(&fiber);
	fiber.uc_stack.ss_sp = s + page;
	fiber.uc_stack.ss_size = 2 * page;
	makecontext(&fiber, run, 0);
	swapcontext(&own, &fiber);
	return p;
}
int main(void) {
	how = getenv("HOW");
	if (!strcmp(how, "main")) begin(0);
	pthread_t t;
	pthread_create(&t, 0, begin, 0);
	for (;;) pause();
}
`

// A signal takes several KB of the stack, more than a small one of the
// program's own may have left.
func TestSmallStacks(t *testing.T) {
	for how, threads := range map[string]int{"main": 1, "thread": 2, "waits": 0} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			c, at := variables(t, fibers, []string{"rounds"}, "HOW="+how, "LD_BIND_NOW=1") // finding a function during a call takes much stack too
			rounds := func() uint32 {
				b, err := c.Read(at[0], 4)
				if err != nil {
					t.Fatal(err)
				}
				return le.Uint32(b)
			}
			for end := time.Now().Add(time.Minute); rounds() == 0; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the program isn't ready")
				}
			}
			time.Sleep(100 * time.Millisecond)
			for range 20 {
				stacks, err := c.Stacks(nil, nil)
				if threads == 0 {
					if err == nil || !strings.Contains(err.Error(), "no room for a signal on its stack") {
						t.Errorf("%d threads, %v", len(stacks), err)
					}
					rounds()
					return
				}
				if err != nil || len(stacks) != threads {
					t.Fatalf("%d threads, %v", len(stacks), err)
				}
				for was, end := rounds(), time.Now().Add(time.Minute); rounds() == was; time.Sleep(time.Millisecond) {
					if time.Now().After(end) {
						t.Fatal("the thread doesn't run")
					}
				}
			}
		})
	}
}

const filtered = `
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <poll.h>
#include <pthread.h>
#include <stddef.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <unistd.h>
volatile unsigned rounds;
static void *thread(void *p) {
	struct sock_filter all[] = {BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
		BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_gettid, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
		BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)};
	struct sock_fprog prog = {sizeof all / sizeof *all, all};
	if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0) || prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &prog)) return p;
	for (;; rounds++) poll(0, 0, 10);
}
int main(void) {
	pthread_t t;
	pthread_create(&t, 0, thread, 0);
	for (;;) pause();
}
`

// The signal that stops a thread has it make system calls, and it may have
// forbidden them. hotcraft's own thread has the filters from the start too.
func TestFilteredThread(t *testing.T) {
	c, at := variables(t, filtered, []string{"rounds"})
	for i, end := uint32(1), time.Now().Add(time.Minute); i < 4; i++ {
		for {
			b, err := c.Read(at[0], 4)
			if err != nil || time.Now().After(end) {
				t.Fatalf("the thread doesn't go on: %v", err)
			}
			if le.Uint32(b) >= 10*i {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if stacks, err := c.Stacks(nil, nil); err == nil || !strings.Contains(err.Error(), "restricts its own system calls") {
			t.Fatalf("%d threads, %v", len(stacks), err)
		}
	}
}

const ring = `
#include <linux/io_uring.h>
#include <pthread.h>
#include <stdlib.h>
#include <sys/mman.h>
#include <sys/syscall.h>
#include <unistd.h>
volatile int ready;
int main(void) {
	struct io_uring_params p = {.flags = getenv("POLLS") ? IORING_SETUP_SQPOLL : 0, .sq_thread_idle = 100000};
	int f = syscall(SYS_io_uring_setup, 8, &p), end[2];
	static char b[8];
	if (f < 0 || pipe(end)) {
		ready = 2;
		for (;;) pause();
	}
	char *q = mmap(0, p.sq_off.array + p.sq_entries * 4, PROT_READ | PROT_WRITE, MAP_SHARED, f, IORING_OFF_SQ_RING);
	struct io_uring_sqe *s = mmap(0, p.sq_entries * sizeof *s, PROT_READ | PROT_WRITE, MAP_SHARED, f, IORING_OFF_SQES);
	s[0] = (struct io_uring_sqe){.opcode = IORING_OP_READ, .fd = end[0], .addr = (unsigned long)b, .len = 1, .flags = IOSQE_ASYNC, .off = -1};
	((unsigned *)(q + p.sq_off.array))[0] = 0;
	__atomic_store_n((unsigned *)(q + p.sq_off.tail), 1, __ATOMIC_RELEASE);
	syscall(SYS_io_uring_enter, f, 1, 0, IORING_ENTER_SQ_WAKEUP, 0, 0);
	ready = 1;
	for (;;) pause();
}
`

// The kernel has threads of its own in a program that uses io_uring. They run
// none of its code, and no signal reaches them.
func TestKernelThreads(t *testing.T) {
	for _, env := range []string{"ASKS=1", "POLLS=1"} {
		c, at := variables(t, ring, []string{"ready"}, env)
		for end := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			names, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/comm", c.PID))
			if slices.ContainsFunc(names, func(n string) bool {
				b, _ := os.ReadFile(n)
				return strings.HasPrefix(string(b), "iou-")
			}) {
				break
			}
			if b, err := c.Read(at[0], 4); err != nil || b[0] == 2 || time.Now().After(end) {
				t.Skipf("no io_uring here: %v", err)
			}
		}
		for range 20 {
			if stacks, err := c.Stacks(nil, nil); err != nil || len(stacks) != 1 {
				t.Fatalf("%d threads, %v", len(stacks), err)
			}
		}
	}
}

// A fork that doesn't answer may run anything.
func TestSilentFork(t *testing.T) {
	k := &fork{Conn: &Conn{Hello: Hello{PID: uint64(os.Getpid())}}, wake: make(chan struct{}, 1)}
	f := &Forks{all: map[*fork]bool{k: true}}
	for range 2 {
		if got := f.Stacks(nil, nil); len(got) != 1 || !got[0].Lost || !got[0].Silent || !got[0].Fork {
			t.Errorf("%+v", got)
		}
	}
}
