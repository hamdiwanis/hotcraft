#define _GNU_SOURCE
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <sys/mman.h>
#include <unistd.h>

int value(void);
void *spin(void *);
extern int (*kept)(void);

static void crowd(void) {
#ifdef __linux__
	const uintptr_t mib = 1 << 20, here = (uintptr_t)crowd & ~(mib - 1);
	for (uintptr_t at = here > 2048 * mib ? here - 2048 * mib : mib; at < here + 2048 * mib; at += mib)
		mmap((void *)at, mib, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE | MAP_FIXED_NOREPLACE, -1, 0);
#endif
}

int main(int argc, char **argv) {
	pthread_t t;
	int spinning = 0;
	(void)argv;
	if (argc > 1) crowd();
	for (;;) {
		int v = value();
		if (v % 500 == 0 && v != spinning && !pthread_create(&t, 0, spin, 0)) spinning = v;
		printf("pid=%d value=%d kept=%d\n", (int)getpid(), v, kept ? kept() : 0);
		fflush(stdout);
		usleep(5000);
	}
}
