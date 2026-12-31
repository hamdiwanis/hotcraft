#include <unistd.h>

int (*kept)(void);
static int total;

static int step(void) { return 1; }

int value(void) { return total + step(); }

void *spin(void *p) {
	for (int n = 1;; n += step()) usleep(1000);
	return p;
}
