#pragma once
#include <string>

struct Shape {
	int side = 3;
	virtual ~Shape() {}
	virtual int area() const { return 0; }
};

struct Square : Shape {
	int area() const override;
};

struct Pair {
	int a, b;
};

inline int scale(int x) { return x * 1; }

int other_bump();
int other_scaled();
int risky(int x);
int guarded(int x);
int from_new_file(int x);
extern int total;
extern thread_local int tls_calls;

extern "C" int c_next(void);
extern "C" const char *c_name(void);

extern int (*const hots[64])(int);
