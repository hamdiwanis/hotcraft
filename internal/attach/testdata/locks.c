#define _GNU_SOURCE
#include <link.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <unistd.h>

static volatile sig_atomic_t stop, holds;
static void on_term(int sig) {
	(void)sig;
	stop = 1;
}
static void on_usr1(int sig) {
	(void)sig;
	holds = !holds;
}

static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
static _Alignas(16) char heap[256 << 20];
static size_t used;

void *malloc(size_t n) {
	pthread_mutex_lock(&lock);
	size_t at = used + 16;
	int fits = n < sizeof heap - at - 16;
	if (fits) {
		used = (at + n + 15) & ~(size_t)15;
		memcpy(heap + at - 16, &n, sizeof n);
	}
	pthread_mutex_unlock(&lock);
	return fits ? heap + at : 0;
}
void free(void *p) {
	(void)p;
	pthread_mutex_lock(&lock);
	pthread_mutex_unlock(&lock);
}
void *calloc(size_t a, size_t b) { return malloc(a * b); }
void *realloc(void *p, size_t n) {
	size_t had = 0;
	if (p) memcpy(&had, (char *)p - 16, sizeof had);
	void *q = malloc(n);
	return q && p ? memcpy(q, p, had < n ? had : n) : q;
}

static void hold(void) { usleep(10000); }

static void *hold_malloc(void *a) {
	pthread_mutex_lock(&lock);
	hold();
	pthread_mutex_unlock(&lock);
	return a;
}

static int in_loader(struct dl_phdr_info *i, size_t n, void *a) {
	(void)i, (void)n, (void)a;
	hold();
	return 1;
}
static void *hold_loader(void *a) {
	dl_iterate_phdr(in_loader, 0);
	return a;
}

static FILE *stream;
static ssize_t in_stream(void *a, const char *p, size_t n) {
	(void)a, (void)p;
	hold();
	return (ssize_t)n;
}
static void *hold_streams(void *a) {
	fputc('a', stream);
	fflush(0);
	return a;
}

static void *again(void *f) {
	while (!stop) {
		if (holds) ((void *(*)(void *))f)(0);
		usleep(1000);
	}
	return 0;
}

int main(void) {
	stream = fopencookie(0, "w", (cookie_io_functions_t){.write = in_stream});
	void *(*all[])(void *) = {hold_malloc, hold_loader, hold_streams};
	pthread_t t[3];
	for (int i = 0; i < 3; i++) pthread_create(&t[i], 0, again, (void *)all[i]);
	signal(SIGUSR1, on_usr1);
	signal(SIGTERM, on_term);
	prctl(PR_SET_PTRACER, PR_SET_PTRACER_ANY, 0, 0, 0);
	while (!stop) usleep(1000);
	for (int i = 0; i < 3; i++) pthread_join(t[i], 0);
	return 0;
}
