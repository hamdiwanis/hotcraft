#include <cstdio>
#include <unistd.h>

#include "lib/part.h"
#include "shape.h"

static const char *label() { return "v1"; }

static int extra() { return 0; }

int main() {
	Shape shape;
	shape.side = 4;
	for (int tick = 1;; tick++) {
		std::printf("tick=%d pid=%d label=%s area=%d twice=%d util=%d part=%d width=%d title=%s extra=%d\n", tick, getpid(), label(), shape.area(),
			    twice(1), util_count(), part_count(), part_width(), part_title(), extra());
		std::fflush(stdout);
		usleep(20000);
	}
}
