#include <csignal>
#include <cstdio>
#include <cstring>
#include <pthread.h>
#include <sys/mman.h>
#include <ucontext.h>
#include <unistd.h>

__attribute__((noinline)) int small(volatile int *p) { return *p + 1; }

static volatile int one = 1, parked, at, sum;
static bool nested;

static bool there(const char *file) { return !access(file, F_OK); }

static void stay() {
	parked = 1;
	while (!there("go")) usleep(1000);
	parked = 0;
}

static void on_other_stack(int) { stay(); }

// Like a garbage collector that stops threads wherever they are.
static void park(int, siginfo_t *, void *uc) {
	long pc = (long)((ucontext_t *)uc)->uc_mcontext.gregs[REG_RIP] - (long)small;
	if (pc <= 0 || pc >= 5 || there("go")) return;
	at = (int)pc;
	if (nested) raise(SIGUSR2);
	else stay();
}

static void *run(void *p) {
	stack_t s = {};
	s.ss_sp = p;
	s.ss_size = 1 << 16;
	if (p) sigaltstack(&s, 0);
	int (*volatile f)(volatile int *) = small;
	for (;;) sum = f(&one);
}

static void context() { run(0); }

// The coroutine's stack is in a large piece of memory, so nothing shows its end.
static void *coroutine(void *) {
	static ucontext_t c;
	getcontext(&c);
	c.uc_stack.ss_sp = mmap(0, 3ul << 30, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
	c.uc_stack.ss_size = 1 << 20;
	makecontext(&c, context, 0);
	setcontext(&c);
	return 0;
}

int main(int, char **argv) {
	setvbuf(stdout, 0, _IOLBF, 0);
	struct sigaction s = {}, o = {};
	s.sa_sigaction = park;
	s.sa_flags = SA_SIGINFO | SA_RESTART;
	sigaction(SIGUSR1, &s, 0);
	o.sa_handler = on_other_stack;
	o.sa_flags = SA_ONSTACK;
	sigaction(SIGUSR2, &o, 0);
	nested = !strcmp(argv[1], "nested");
	static char stack[1 << 16];
	pthread_t t;
	bool other = !strcmp(argv[1], "coroutine");
	pthread_create(&t, 0, other ? coroutine : run, stack);
	for (int tick = 0;; tick++) {
		for (int i = 0; !other && !parked && !there("go") && i < 200; i++) {
			pthread_kill(t, SIGUSR1);
			usleep(50 + i % 7);
		}
		printf("pid=%d tick=%d parked=%d at=%d sum=%d\n", (int)getpid(), tick, parked, at, sum);
		usleep(20000);
	}
}
