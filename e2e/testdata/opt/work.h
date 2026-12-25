#pragma once

void work(int tick);
void busy();
void often();
void holds(int x);
int same_a(int x);
int same_b(int x);
int other_percent(int x);
extern int (*const small[3])(void);

struct Shape {
	virtual ~Shape() {}
	virtual int area() = 0;
};
Shape *make_shape();

inline int clamp(int x) { return x < 100 ? x : 100; }
static inline int percent(int x) { return clamp(x) * 1; }
