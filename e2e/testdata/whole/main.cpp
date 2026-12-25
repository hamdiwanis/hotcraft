#include "whole.h"
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <thread>
#include <unistd.h>

char notes[256];

int note(const char *what) {
	static int n = 0;
	strcat(strcat(notes, what), ",");
	return ++n;
}

NUMBER one = 1;

static int sum() {
	int n = 0;
	for (const int *p = numbers; p != numbers_end; p++) n += *p;
	return n;
}

int main() {
	int limit = getenv("TICKS") ? atoi(getenv("TICKS")) : 1 << 30;
	auto add = adder(20);
	for (int tick = 1; tick <= limit; tick++) {
		int elsewhere = 0;
		std::thread([&] { elsewhere = third(); }).join();
		printf("tick=%d first=%d second=%d third=%d elsewhere=%d c=%d zoo=%s add=%d sum=%d notes=%s", tick, first(), second(), third(), elsewhere, c_total(),
		       zoo().c_str(), add(1), sum(), notes);
		printf(" pid=%d\n", (int)getpid());
		fflush(stdout);
		usleep(5000);
	}
}
