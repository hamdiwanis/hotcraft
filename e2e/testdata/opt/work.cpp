#include "work.h"
#include <atomic>
#include <cstdio>
#include <functional>
#include <stdexcept>
#include <unistd.h>

#define NOINLINE __attribute__((noinline))
#ifndef FLAG
#define FLAG int
#endif

static std::atomic<int> wrong{0};
static int counter = 0;
static int limit = 7; // nothing writes it
static int last;      // nothing reads it
static FLAG seen = 0; // 0 or 1
static volatile int held;
static volatile int zero;

NOINLINE static int leaf(int x) { return x * 3 + 1; }

// Keeps a to d in registers that leaf leaves alone.
NOINLINE int keeps(int a, int b, int c, int d) {
	int r = leaf(a);
	return r + a * 10 + b * 100 + c * 1000 + d * 10000;
}

NOINLINE static int scaled(int x, int by) {
	return x * by + (x ^ by) % 3;
}
int uses_scaled(int x) { return scaled(x, 3) + scaled(x + 1, 3); }

NOINLINE static int range(int x) { return x & 3; }
int uses_range(int x) { return range(x) > 3 ? 1000 : 1; }

NOINLINE static int pure(int x) { return x * x; }
int uses_pure(int x) { return pure(x) + pure(x); }

NOINLINE static void fails(int x) {
	if (x > 0) throw std::runtime_error("fails");
	throw std::logic_error("less");
}
NOINLINE int uses_fails(int x) {
	try {
		fails(x);
	} catch (const std::exception &e) {
		return e.what()[0];
	}
	return -1;
}

struct Big {
	int a[6];
};
NOINLINE static int part(const Big &b, int unused) {
	return b.a[1] + b.a[4];
}
int uses_part(int x) {
	Big b = {{x, x + 1, x + 2, x + 3, x + 4, x + 5}};
	return part(b, x);
}

NOINLINE static long deep(int n, int m) { return n ? deep(n - 1, m) + m : counter * 0; }

NOINLINE int choice(int x) {
	switch (x) {
	case 0: return 11;
	case 1: return counter ? 12 : 0;
	case 2: return leaf(3);
	case 3: return 14 + limit;
	case 4: return uses_range(1) + 5;
	case 5: return 77;
	}
	return 0;
}

NOINLINE int loops(int n) {
	int s = 0;
	do s += n * n; while (--n > 0);
	return s;
}

NOINLINE static int called(int x) { return x + 5; }
static int (*volatile pointer)(int) = called;

std::function<int(int)> callback(int base) {
	return [base](int x) { return base + x; };
}
static std::function<int(int)> kept = callback(600);

struct Rect : Shape {
	int w = 4, h = 5;
	int area() override { return w * h; }
};
Shape *make_shape() { return new Rect; }
static Shape *shape = make_shape();

#ifdef __OPTIMIZE__
#define HOW "fast"
#else
#define HOW "plain"
#endif
static const char *how() { return HOW; }
static const char *(*volatile how_pointer)() = how;

NOINLINE static double mean(double a, double b) { return (a + b) * 0.5; }

// Runs forever.
NOINLINE void busy() {
	for (int i = 1;; i = i % 1000 + 1) {
		if (scaled(i, 3) != i * 3 + (i ^ 3) % 3) wrong++;
		usleep(100);
	}
}

// Needs the result only once.
NOINLINE static int rate(int x) { return x * 7 + 1; }
void holds(int x) {
	for (;;) {
		held = rate(x);
		usleep(1000);
	}
}

// Is there most of the time.
NOINLINE static int stays(int x) {
	int r = leaf(x);
	usleep(50000);
	return leaf(x) + r;
}
void often() {
	for (;;) {
		if (stays(4) < 10) wrong++;
		usleep(3000);
	}
}

NOINLINE void work(int tick) {
	counter++;
	last = tick;
	if (tick > 3) seen = 1;
	int z = zero;
	printf("counter=%d keeps=%d scaled=%d range=%d pure=%d fails=%d part=%d deep=%ld choice=%d,%d,%d loops=%d called=%d "
	       "callback=%d area=%d mean=%.2f same=%d/%d small=%d/%d percent=%d/%d limit=%d seen=%d held=%d wrong=%d how=%s/%s\n",
	       counter, keeps(1 + z, 2 + z, 3 + z, 4 + z), uses_scaled(5 + z), uses_range(6 + z), uses_pure(7 + z), uses_fails(1 + z),
	       uses_part(1 + z), deep(5 + z, 2), choice(1 + z), choice(3 + z), choice(5 + z), loops(3 + z), pointer(1), kept(6),
	       shape->area(), mean(1 + z, 2), same_a(2), same_b(2), small[0](), small[1](), percent(50 + z), other_percent(50 + z), limit, seen, held, wrong.load(), HOW, how_pointer());
}
