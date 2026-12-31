#pragma once

struct Shape {
	int side;
};

inline int scale(int x) { return x * 1; }

int step(int x);
int other_bump();
int other_scaled();
int from_new_file(int x);
extern int total;
extern thread_local int tls_calls;

extern "C" int c_next(void);
