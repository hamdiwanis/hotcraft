#define _GNU_SOURCE
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

int value(void);
void *spin(void *);
extern int (*kept)(void);

// crowd takes all free memory near the program but what hotcraft has for new
// code. That begins with the first code that no file has.
static int crowd(int all) {
#ifdef __linux__
	const uintptr_t mib = 1 << 20, here = (uintptr_t)crowd & ~(mib - 1);
#ifdef __aarch64__
	const uintptr_t first = 32 * mib;
#else
	const uintptr_t first = 64 * mib;
#endif
	uintptr_t pool = 0;
	char line[512], rights[5];
	FILE *maps = all ? 0 : fopen("/proc/self/maps", "r");
	while (maps && !pool && fgets(line, sizeof line, maps)) {
		unsigned long from, inode;
		if (sscanf(line, "%lx-%*x %4s %*s %*s %lu", &from, rights, &inode) == 3 && rights[2] == 'x' && !inode && !strchr(line, '[')) pool = from;
	}
	if (maps) fclose(maps);
	if (!pool && !all) return 0;
	for (uintptr_t at = here > 2048 * mib ? here - 2048 * mib : mib; at < here + 2048 * mib; at += mib)
		if (all || at + mib <= pool || at >= pool + first)
			mmap((void *)at, mib, PROT_NONE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE | MAP_FIXED_NOREPLACE, -1, 0);
#endif
	return 1;
}

int main(int argc, char **argv) {
	pthread_t t;
	int spinning = 0;
	int crowded = argc < 2 || (!strcmp(argv[1], "all") && crowd(1));
	for (;;) {
		int v = value();
		if (!crowded && v > 1) crowded = crowd(0); // the first patch is complete
		if (v % 500 == 0 && v != spinning && !pthread_create(&t, 0, spin, 0)) spinning = v;
		printf("pid=%d value=%d kept=%d\n", (int)getpid(), v, kept ? kept() : 0);
		fflush(stdout);
		usleep(5000);
	}
}
