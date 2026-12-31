#include <string.h>
#include "table.h"

static const char title[] = "old";

int more(void) {
  int sum = 0;
  for (int i = 0; i < COUNT(costs); i++) sum += costs[i];
  for (int i = 0; i < nkeys; i++) sum += 100 * keys[i].fn(1);
  return sum;
}

int title_size(char *to) {
  strcpy(to, title);
  return COUNT(title);
}
