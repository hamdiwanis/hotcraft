#pragma once

#define NOINLINE __attribute__((noinline, aligned(16)))
#ifdef FAR
#define FUNCTION NOINLINE
#else
#define FUNCTION NOINLINE static
#endif

struct Big {
	int a[6];
};

typedef double Four __attribute__((vector_size(32)));

extern int effects, watched, other, seen;
extern int *volatile saved;

NOINLINE static int both(int x) {
	seen = x;
	return x;
}

#ifdef FAR
int computes(int x);
void writes(int x);
int quiet(int x);
void fails(int x);
int spares(int x);
int part(const Big &b, int unused);
int argument(int x, int by);
int user(int x);
int fixed(int x);
void looks(int *p);
void poke();
int beside(int x);
__attribute__((const)) int leaf(int x);
int vectors(int x);
int run();
#else
#define beside(x) x
#endif
