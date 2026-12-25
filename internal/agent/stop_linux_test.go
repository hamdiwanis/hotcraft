package agent

import "testing"

const slowToStop = `
#include <dlfcn.h>
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stdlib.h>
#include <sys/syscall.h>
#include <time.h>
#include <unistd.h>

static long (*real)(long, ...);
static _Thread_local int slow;
static unsigned dice;

static void rest(long us) {
	struct timespec t = {0, us * 1000};
	nanosleep(&t, 0);
}

long syscall(long n, ...) {
	if (!real) real = (long (*)(long, ...))dlsym(RTLD_NEXT, "syscall");
	long a[6];
	va_list l;
	va_start(l, n);
	for (int i = 0; i < 6; i++) a[i] = va_arg(l, long);
	va_end(l);
	if (n == SYS_gettid && slow) rest(700 + rand_r(&dice) % 800);
	if (n == SYS_getdents64) rest(200);
	return real(n, a[0], a[1], a[2], a[3], a[4], a[5]);
}

pid_t getpid(void) {
	if (slow && rand_r(&dice) % 2) rest(800);
	return (pid_t)syscall(SYS_getpid);
}

static void *deaf(void *p) {
	sigset_t all, old;
	sigfillset(&all);
	for (;;) {
		pthread_sigmask(SIG_BLOCK, &all, &old);
		rest(1000);
		pthread_sigmask(SIG_SETMASK, &old, 0);
		rest(1000);
	}
	return p;
}

int main(void) {
	pthread_t t;
	pthread_create(&t, 0, deaf, 0);
	slow = 1;
	for (;;) rest(100);
}
`

// A stop that fails starts again. What a slow thread still reports for the one
// before doesn't count.
func TestStopAgain(t *testing.T) {
	c, _, _ := start(t, slowToStop, []string{"-rdynamic", "-pthread"})
	for i := range 500 {
		threads, err := c.Threads()
		if err != nil {
			t.Fatal(err)
		}
		if len(threads) != 2 || threads[0].SP == 0 || threads[1].SP == 0 || threads[0].SP == threads[1].SP {
			t.Errorf("stop %d missed a thread", i)
		}
	}
}
