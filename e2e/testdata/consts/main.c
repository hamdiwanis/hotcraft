#include <stdio.h>
#include <unistd.h>
#include "table.h"

static const struct entry *const entries[] = {&entry};
const int *holder = &held;

static int sum(void) { return limits[0] + limits[1] + limits[2]; }
static int count(void) {
  int all = 0;
  for (int i = 0; i < length; i++)
    all += longer[i];
  return all;
}
static const char *name(void) { return entries[0]->name; }
static int call(void) { return entries[0]->fn(10); }
static int hold(void) { return *holder; }

int main(void) {
  for (int tick = 1;; tick++) {
    printf("tick=%d pid=%d sum=%d count=%d name=%s call=%d hold=%d\n", tick, getpid(), sum(), count(), name(), call(), hold());
    fflush(stdout);
    usleep(20000);
  }
}
