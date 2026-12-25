#include "table.h"

static int twice(int n) { return 2 * n; }
static int thrice(int n) { return 3 * n; }

const int limits[3] = {1, 2, 3};
const int longer[] = {1, 2, 3};
const int length = sizeof longer / sizeof longer[0];
const struct entry entry = {"one", twice};
const int held = 5;

int unused(void) { return thrice(1); }
