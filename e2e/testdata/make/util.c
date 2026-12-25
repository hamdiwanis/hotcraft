#include "lib/part.h"

static int count(void) {
	static int n;
	return ++n;
}

int util_count(void) { return count() + 0; }
