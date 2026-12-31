#include "work.h"

int same_a(int x) { return x * 31 + 7; }
int same_b(int x) { return x * 31 + 7; }

int other_percent(int x) { return percent(x); }

static int one(void) { return 1; }
static int none(void) { return 0; }
static int two(void) { return 2; }
int (*const small[3])(void) = {one, none, two};
