#include "facts.h"

#if defined FAR || defined INSIDE

FUNCTION int computes(int x) { return x * x; }

FUNCTION void writes(int x) { other += x; }

FUNCTION int quiet(int x) { return x; }

FUNCTION void fails(int x) { throw x + 1; }

FUNCTION int spares(int x) { return x + 2; }

FUNCTION int part(const Big &b, int unused) { return b.a[1]; }

FUNCTION int argument(int x, int by) { return x * by + (x ^ by) % 3; }
FUNCTION int user(int x) {
	__asm__ volatile("nop\n\tnop\n\tnop\n\tnop"); // or it is too small for a jump
	return argument(x, 3);
}

FUNCTION int fixed(int x) {
	other = x;
	return 5;
}

FUNCTION void looks(int *p) { *p += 1; }
FUNCTION void poke() {
	if (saved) ++*saved;
}

FUNCTION int leaf(int x) { return x ^ 5; }

FUNCTION int vectors(int x) {
	other = x;
	return x + 6;
}

#endif

#ifdef FAR
int effects, watched, other, seen;
int *volatile saved;

NOINLINE int beside(int x) {
	try {
		return both(x);
	} catch (int e) {
		return e + 1;
	}
}
#endif

#ifdef CALLEES_IN_PROGRAM
int main() { return run(); }
#endif
