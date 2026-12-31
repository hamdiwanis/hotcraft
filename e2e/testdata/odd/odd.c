#include "odd.h"
#include <stdint.h>

int started = 0;
__attribute__((constructor)) static void start(void) { started += 1; }

int one(void) { return 1; }
int two(void) { return 2; }
#ifdef __APPLE__
int name(void) { return one(); }
#else
int name(void) __attribute__((alias("one")));
#endif

int calls(void) {
	int sum = 0;
	// FIRST
	{
		static int n = 10;
		sum += n++;
	}
	{
		static int n = 20;
		sum += n += 2;
	}
	return sum;
}

int other(void) { return maybe ? maybe() : 0; }

int whole = 5;
int even(void) {
	uintptr_t at = (uintptr_t)&whole;
	return at % 1024 == 0;
}

int interp(int n) {
	static const void *const steps[] = {&&add, &&twice, &&done};
	int at = 0;
	goto *steps[at];
add:
	n += 1;
	goto *steps[++at];
twice:
	n *= 2;
	goto *steps[++at];
done:
	return n;
}
