#include "part.h"

static int count(void) {
	static int n;
	return ++n;
}

int part_count(void) { return count() + 1000; }
const char *part_title(void) { return TITLE[0] == 'a' ? "part" : "wrong"; }
