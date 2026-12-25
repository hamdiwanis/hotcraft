package agent

import (
	"net"
	"testing"
)

const execs = `
#include <dlfcn.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>

static long (*real)(long, ...);
static volatile int asked, blocked, sent;

static void until(volatile int *is) {
	while (!*is) usleep(100);
}

long syscall(long n, ...) {
	if (!real) real = (long (*)(long, ...))dlsym(RTLD_NEXT, "syscall");
	long a[6];
	va_list l;
	va_start(l, n);
	for (int i = 0; i < 6; i++) a[i] = va_arg(l, long);
	va_end(l);
	if (n == SYS_rt_tgsigqueueinfo) {
		asked = 1;
		until(&blocked);
	}
	long is = real(n, a[0], a[1], a[2], a[3], a[4], a[5]);
	if (n == SYS_rt_tgsigqueueinfo) sent = 1;
	return is;
}

int main(int argc, char **argv) {
	sigset_t all;
	sigfillset(&all);
	if (argc > 1) {
		sigprocmask(SIG_UNBLOCK, &all, 0);
		return 0;
	}
	if (!fork()) {
		alarm(30);
		until(&asked);
		sigprocmask(SIG_BLOCK, &all, 0);
		blocked = 1;
		until(&sent);
		execl(argv[0], argv[0], "again", (char *)0);
	}
	int status = -1;
	wait(&status);
	printf("%d", status);
	return 0;
}
`

// aFork waits for one of the program.
func aFork(t *testing.T, l *net.UnixListener) *Conn {
	t.Helper()
	u, err := l.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	_, h, _, err := ReadKnock(u)
	if err != nil || h == nil {
		t.Fatalf("it isn't a fork: %v", err)
	}
	k := listen(u)
	k.Hello = *h
	return k
}

// The signal that stops a fork may come when that goes on with another program.
func TestStopExec(t *testing.T) {
	l := door(t)
	_, _, end := start(t, l, execs, []string{"-rdynamic", "-pthread"})
	aFork(t, l).Threads()
	if status := end(); status != "0" {
		t.Errorf("the fork's next program ended with status %s", status)
	}
}

const reopens = `
#include <dlfcn.h>
#include <fcntl.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <sys/prctl.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <unistd.h>

long syscall(long n, ...) {
	static long (*real)(long, ...);
	if (!real) real = (long (*)(long, ...))dlsym(RTLD_NEXT, "syscall");
	long a[6];
	va_list l;
	va_start(l, n);
	for (int i = 0; i < 6; i++) a[i] = va_arg(l, long);
	va_end(l);
	long is = real(n, a[0], a[1], a[2], a[3], a[4], a[5]);
	if (n == SYS_openat) usleep(300);
	return is;
}

int main(void) {
	if (!fork()) {
		prctl(PR_SET_PDEATHSIG, SIGKILL);
		for (;;) {
			close(0);
			if (open("/dev/null", O_RDONLY) != 0) _exit(2);
		}
	}
	int status = -1;
	wait(&status);
	printf("%d", status);
	return 0;
}
`

// A fork with one thread knows which number its next file gets.
func TestStopFiles(t *testing.T) {
	l := door(t)
	_, _, end := start(t, l, reopens, []string{"-rdynamic", "-pthread"})
	k := aFork(t, l)
	for i := range 100 {
		if _, err := k.Threads(); err != nil {
			t.Fatalf("stop %d: %v; the fork ended with status %s", i, err, end())
		}
	}
}
