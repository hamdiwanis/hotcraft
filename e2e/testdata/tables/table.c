#include "table.h"

static int twice(int n) { return 2 * n; }
static int thrice(int n) { return 3 * n; }

const struct key keys[] = {{"two", twice}, {"three", thrice}};
const int nkeys = COUNT(keys);
