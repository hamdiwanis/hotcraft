#include "part.h"
#include <cstdio>
#include <unistd.h>

static void step() {
	static int tick;
	Pair p = {1, 2};
	std::printf("tick=%d pid=%d label=%s sum=%d\n", ++tick, (int)getpid(), "v1", sum(p));
	std::fflush(stdout);
}

int main() {
	for (;;) {
		step();
		usleep(20000);
	}
}
