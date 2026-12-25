#include "frames.h"
#include "hotcraft.h"
#include <pthread.h>
#include <signal.h>
#include <stdarg.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>

static char trace[1 << 16];
static bool inside;
static pthread_t looper;

int first() { return 1; }

void say(const char *format, ...) {
	size_t n = strlen(trace);
	va_list args;
	va_start(args, format);
	vsnprintf(trace + n, sizeof trace - n, format, args);
	va_end(args);
}

const char *place() { return !pthread_equal(pthread_self(), looper) ? "own" : inside ? "frame" : "?"; }

HOTCRAFT_BEFORE_PATCH(b_main) { say("b_main:%d:%s,", first(), place()); }
HOTCRAFT_AFTER_PATCH(b_main) { say("b_main:%d:%d:%s,", first(), patch->count, patch->functions[0]); }

// EXTRA

#ifdef SLOW
static void stay(const char *hook) {
	if (rename(hook, "running")) return;
	while (access("running", F_OK) == 0) usleep(1000);
}

HOTCRAFT_BEFORE_PATCH(k) { stay("before"); say("k,"); }
HOTCRAFT_AFTER_PATCH(k) { say("k:%d:%d,", patch->failed, first()); stay("after"); }
HOTCRAFT_AFTER_PATCH(l) { say("l:%d:%d;", patch->failed, first()); }
#endif

static volatile sig_atomic_t asked;

static void on_term(int) {
	asked = 1;
	unlink("pause");
}

static double now() {
	timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return t.tv_sec + t.tv_nsec / 1e9;
}

static bool there(const char *name) { return access(name, F_OK) == 0; }

static int in_fork() {
	pid_t child = fork();
	if (!child) {
#ifndef NO_FRAMES
		hotcraft_frame();
#endif
		_exit(7);
	}
	int status = 0;
	waitpid(child, &status, 0);
	return WEXITSTATUS(status);
}

static void round(int tick) {
	static int torn, forked;
	int a = first(), b = second();
	for (double end = now() + 0.002; now() < end;) torn += first() != a || second() != b;
	if (there("fork") && !forked) forked = in_fork();
	printf("tick=%d pid=%d first=%d second=%d torn=%d forked=%d trace=%s\n", tick, (int)getpid(), a, b, torn, forked, trace);
	fflush(stdout);
}

static void *busy(void *) {
	for (;;) usleep(second() > 0 ? 100 : 200);
}

int main(int argc, char **argv) {
	if (argc > 1 && chdir(argv[1])) _exit(1);
	looper = pthread_self();
	signal(SIGTERM, on_term);
	pthread_t t;
	pthread_create(&t, 0, busy, 0);
	int last = getenv("TICKS") ? atoi(getenv("TICKS")) : 0;
	for (int tick = 1; tick != last; tick++) {
		round(tick);
#ifndef NO_FRAMES
		if (there("pause")) continue;
		inside = true;
		hotcraft_frame();
		inside = false;
		if (asked) _exit(3);
#endif
	}
	_exit(0);
}
