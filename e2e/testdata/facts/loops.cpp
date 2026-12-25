#include "facts.h"
#include <atomic>
#include <cstdio>
#include <thread>
#include <unistd.h>

#ifndef FAR
#define INSIDE
#include "callees.cpp"
#endif

int effects, watched, other;
int *volatile saved;
static volatile int one = 1;

typedef std::atomic<int> &Out;

static void computes_loop(Out out) {
	for (;; usleep(500)) out = computes(one + 2) + computes(3);
}

static void writes_loop(Out out) {
	for (;; usleep(500)) {
		int before = watched;
		writes(one);
		out = watched - before;
	}
}

static void quiet_loop(Out out) {
	for (;; usleep(500)) {
		try {
			out = quiet(one);
		} catch (int e) {
			out = e;
		}
	}
}

static void fails_loop(Out out) {
	for (;; usleep(500)) {
		try {
			fails(one);
			out = 77;
		} catch (int e) {
			out = e;
		}
	}
}

static void spares_loop(Out out) {
	for (;; usleep(500)) {
		int a = one, b = one, c = one, d = one, e = one;
		int r = spares(one);
		out = r + a * 10 + b * 100 + c * 1000 + d * 10000 + e * 100000;
	}
}

static void part_loop(Out out) {
	for (;; usleep(500)) {
		int n = one;
		Big b = {{n, n + 1, n + 2, n + 3, n + 4, n + 5}};
		out = part(b, n);
	}
}

static void argument_loop(Out out) {
	for (;; usleep(500)) out = argument(one, 3);
}

static void fixed_loop(Out out) {
	for (;; usleep(500)) out = fixed(one) * 2;
}

static void looks_loop(Out out) {
	for (;; usleep(500)) {
		int v = one;
		looks(&v);
		int before = v;
		poke();
		out = v - before;
	}
}

int main() {
	static std::atomic<int> out[9];
	void (*loops[])(Out) = {computes_loop, writes_loop, quiet_loop, fails_loop, spares_loop, part_loop, argument_loop, fixed_loop, looks_loop};
	for (int i = 0; i < 9; i++) std::thread(loops[i], std::ref(out[i])).detach();
	for (int tick = 1;; tick++) {
		usleep(10000);
		printf("tick=%d pid=%d computes=%d writes=%d quiet=%d fails=%d spares=%d part=%d argument=%d fixed=%d looks=%d user=%d\n", tick, (int)getpid(),
		       out[0].load(), out[1].load(), out[2].load(), out[3].load(), out[4].load(), out[5].load(), out[6].load(), out[7].load(), out[8].load(), user(one));
		fflush(stdout);
	}
}
