#include <stdio.h>
#include <time.h>

struct message {
	int version, n;
};

struct view {
	int width;
};

static inline int version(void) { return 1; }

int twice(int x);

static inline long now(void) {
	struct timespec t;
	clock_gettime(CLOCK_REALTIME, &t);
	return t.tv_sec * 1000L + t.tv_nsec / 1000000;
}
