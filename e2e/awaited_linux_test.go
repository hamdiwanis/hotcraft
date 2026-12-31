package e2e

import (
	"cmp"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// awaits has a thread that waits for every signal, or blocks them all, and one that has the C library send its own.
const awaits = `#define _GNU_SOURCE
#include <dirent.h>
#include <errno.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/signalfd.h>
#include <sys/wait.h>
#include <unistd.h>
int value(void) { return 1; }
static sigset_t all;
static char *how;
static volatile int got, early, ids;
static void *others(void *a) {
	pthread_sigmask(SIG_BLOCK, &all, 0);
	if (!strcmp(how, "blocks")) {
		struct epoll_event e;
		for (int f = epoll_create1(0);;) epoll_wait(f, &e, 1, -1);
	}
	int f = signalfd(-1, &all, 0);
	for (;;) {
		int n = 0;
		siginfo_t si;
		struct signalfd_siginfo s;
		if (!strcmp(how, "sigwait")) sigwait(&all, &n);
		else if (!strcmp(how, "signalfd")) n = read(f, &s, sizeof s) == sizeof s ? (int)s.ssi_signo : -1;
		else n = sigwaitinfo(&all, &si);
		if (n > 0) got = n;
		else early++;
	}
	return a;
}
static void *asks(void *a) {
	for (;; ids++) {
		if (setuid(getuid())) return a;
		usleep(500);
	}
}
static void *report(void *a) {
	for (int tick = 1;; tick++) {
		printf("tick=%d value=%d got=%d early=%d ids=%d pid=%d\n", tick, value(), got, early, ids, getpid());
		fflush(stdout);
		usleep(5000);
	}
	return a;
}
int main(int argc, char **argv) {
	(void)argc;
	pthread_t t;
	sigfillset(&all);
	how = argv[1];
	if (!strcmp(how, "fork") && fork()) return wait(0) < 0;
	sigset_t was;
	pthread_sigmask(SIG_BLOCK, &all, &was);
	pthread_create(&t, 0, report, 0);
	if (!strcmp(how, "sigwait") || !strcmp(how, "blocks")) pthread_create(&t, 0, asks, 0);
	others(0);
}
`

// The usual signal thread must never get a signal of hcc.
func TestAwaitedSignals(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"sigwait", "sigwaitinfo", "signalfd", "blocks", "fork"} {
		for _, pause := range []string{"", "signals"} {
			t.Run(how+cmp.Or(pause, " ptrace"), func(t *testing.T) {
				t.Parallel()
				a := buildFiles(t, map[string]string{"main.c": awaits}, func(string) []string { return []string{"-g", "-O0", "-pthread"} })
				a.env = []string{"HOTCRAFT_PAUSE=" + cmp.Or(pause, os.Getenv("HOTCRAFT_PAUSE"))}
				a.start(os.Getenv("HOTCRAFT_FAST"), nil, how)
				st := a.next()
				for i := 1; i <= 10; i++ {
					a.patched(a.edit("main.c", "return "+itoa(i)+"; }", "return "+itoa(i+1)+"; }"), "value")
					a.poll("the new code", func() bool { st = a.next(); return st["value"] == itoa(i+1) })
				}
				a.want(st, "got", "0", "early", "0")
				if ids := st.num("ids"); ids > 0 {
					a.poll("setuid to go on", func() bool { return a.next().num("ids") > ids+10 })
				}
				if how == "blocks" {
					return
				}
				pid, _ := strconv.Atoi(st["pid"])
				syscall.Kill(pid, syscall.SIGUSR1)
				a.poll("its own signal", func() bool { return a.next()["got"] == "10" })
				if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "old code") {
					t.Error(log)
				}
			})
		}
	}
}
