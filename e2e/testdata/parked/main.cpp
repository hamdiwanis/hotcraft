#include <csignal>
#include <cstdio>
#include <cstring>
#include <pthread.h>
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
	sigaltstack(&s, 0);
	int (*volatile f)(volatile int *) = small;
	for (;;) sum = f(&one);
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
	pthread_create(&t, 0, run, stack);
	for (int tick = 0;; tick++) {
		for (int i = 0; !parked && !there("go") && i < 200; i++) {
			pthread_kill(t, SIGUSR1);
			usleep(50 + i % 7);
		}
		printf("pid=%d tick=%d parked=%d at=%d sum=%d\n", (int)getpid(), tick, parked, at, sum);
		usleep(20000);
	}
}
