// Threads that use malloc, load libraries, and start other threads all the
// time. It ends with 0 after SIGTERM, and with 1 if memory changed that
// shouldn't have.
#define _GNU_SOURCE
#include <dlfcn.h>
#include <pthread.h>
#include <signal.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static volatile sig_atomic_t stop;
static int bad;
static void on_term(int s) { (void)s; stop = 1; }

static void *memory(void *arg) {
	unsigned seed = (unsigned)(uintptr_t)arg;
	unsigned char *p[64] = {0};
	size_t len[64] = {0};
	while (!stop) {
		int i = rand_r(&seed) % 64;
		for (size_t k = 0; k < len[i]; k++)
			if (p[i][k] != (unsigned char)(i + 1)) __atomic_store_n(&bad, 1, __ATOMIC_SEQ_CST);
		free(p[i]);
		len[i] = (size_t)rand_r(&seed) % (rand_r(&seed) % 8 ? 300 : 200000);
		p[i] = malloc(len[i]);
		memset(p[i], i + 1, len[i]);
	}
	return 0;
}

static void *libraries(void *arg) {
	while (!stop) {
		void *h = dlopen("libresolv.so.2", RTLD_NOW);
		if (!h || !dlsym(h, "ns_initparse")) __atomic_store_n(&bad, 1, __ATOMIC_SEQ_CST);
		else dlclose(h);
	}
	return arg;
}

static void *nothing(void *arg) { return malloc(100) ? arg : 0; }

static void *threads(void *arg) {
	while (!stop) {
		pthread_t t;
		if (!pthread_create(&t, 0, nothing, 0)) pthread_join(t, 0);
	}
	return arg;
}

int main(void) {
	signal(SIGTERM, on_term);
	pthread_t t[4];
	void *(*all[])(void *) = {memory, libraries, libraries, threads};
	for (int i = 0; i < 4; i++) pthread_create(&t[i], 0, all[i], (void *)(uintptr_t)(i + 1));
	memory((void *)7);
	for (int i = 0; i < 4; i++) pthread_join(t[i], 0);
	return bad;
}
