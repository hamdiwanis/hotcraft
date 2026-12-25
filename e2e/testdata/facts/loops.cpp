#include "facts.h"
#include <atomic>
#include <cstdio>
#include <thread>
#include <unistd.h>

#ifndef FAR
#define INSIDE
#include "callees.cpp"
int effects, watched, other, seen;
int *volatile saved;
#endif

static volatile int one = 1;
static volatile Four four = {1, 2, 3, 4};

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

static void both_loop(Out out) {
	for (;; usleep(500)) {
		try {
			out = both(one);
		} catch (int e) {
			out = e;
		}
	}
}

NOINLINE static int chain(int x) { return leaf(x) * 2 + x; }
static void chain_loop(Out out) {
	int n = one;
	for (;; usleep(500)) out = chain(n);
}

static void vectors_loop(Out out) {
	for (;; usleep(500)) {
		Four a = four;
		int r = vectors(one);
		a += a;
		out = r + (int)(a[0] + a[1] + a[2] + a[3]);
	}
}

#ifdef CALLEES_IN_PROGRAM
int run() {
#else
int main() {
#endif
	static std::atomic<int> out[12];
	void (*loops[])(Out) = {computes_loop, writes_loop, quiet_loop, fails_loop, spares_loop, part_loop, argument_loop, fixed_loop, looks_loop, both_loop, chain_loop, vectors_loop};
	for (int i = 0; i < 12; i++) std::thread(loops[i], std::ref(out[i])).detach();
	for (int tick = 1;; tick++) {
		usleep(10000);
		printf("tick=%d pid=%d computes=%d writes=%d quiet=%d fails=%d spares=%d part=%d argument=%d fixed=%d looks=%d both=%d chain=%d user=%d beside=%d vectors=%d\n", tick, (int)getpid(),
		       out[0].load(), out[1].load(), out[2].load(), out[3].load(), out[4].load(), out[5].load(), out[6].load(), out[7].load(), out[8].load(), out[9].load(), out[10].load(), user(one), beside(one), out[11].load());
		fflush(stdout);
	}
}
