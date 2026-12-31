#pragma once
#include <string>

struct Shape {
	int side = 3;
	virtual ~Shape() {}
	virtual int area() const { return 0; }
};

struct Point {
	int x, y;
};

struct Part {
	int size;
};

inline int scale(int x) { return x * 1; }

inline int &tally() {
	static int n = 0;
	return n;
}

int engine_tick();
int engine_total_seen();
int engine_tls_seen();
int engine_risky(int x);
int engine_guarded(int x);
int engine_scaled();
int engine_tally();
int engine_press();
Shape *engine_shape();
const char *engine_common();
extern int engine_total;
extern thread_local int engine_tls;

__attribute__((visibility("hidden"))) const char *common_name();
