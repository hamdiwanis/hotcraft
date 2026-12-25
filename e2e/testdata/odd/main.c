#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#include "odd.h"

int main(void) {
	int limit = getenv("TICKS") ? atoi(getenv("TICKS")) : 1 << 30;
	for (int tick = 1; tick <= limit; tick++) {
		printf("tick=%d name=%d calls=%d started=%d other=%d even=%d interp=%d", tick, name(), calls(), started, other(), even(), interp(3));
		printf(" picked=%d placed=%d", picked(), placed());
		printf(" pid=%d\n", (int)getpid());
		fflush(stdout);
		usleep(5000);
	}
}
