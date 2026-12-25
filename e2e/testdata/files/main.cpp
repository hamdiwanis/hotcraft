#include "app.h"
#include <stdio.h>
#include <unistd.h>

static int counter = 0; // other.cpp and util.c have one too
int total = 1000;
thread_local int tls_calls = 0;

int step(int x) {
	static int calls = 0;
	calls++;
	tls_calls++;
	total += x;
	return calls;
}

int extra() { return 0; }

int main() {
	for (int tick = 1;; tick++) {
		counter += 1;
		int calls = step(1);
		printf("tick=%d pid=%d calls=%d counter=%d total=%d tls=%d other=%d scaled=%d c=%d extra=%d\n",
		       tick, (int)getpid(), calls, counter, total, tls_calls, other_bump(), other_scaled(), c_next(), extra());
		fflush(stdout);
		usleep(5000);
	}
}
