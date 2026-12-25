#include "work.h"

int left() { return 1; }

int right() { return 1; }

static int check(int x) {
	if (x > 0) throw x;
	return x;
}

int thrown() {
	try {
		return check(1);
	} catch (int x) {
		return x;
	}
}
