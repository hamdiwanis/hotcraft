#include <pthread.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
#include "table.h"

static const char *const names[] = {"a", "b"};
static const int grid[][2] = {{1, 2}, {3, 4}};
static const int beats[] = {1, 1};
static const int held[] = {5, 6};
const int *holder = held;
int levels[] = {1, 2};
APART static int left(int n) {
  static const int one[] = {1, 2, 3, 4, 5, 6, 7, 8};
  return one[n & 7];
}
APART static int right(int n) {
  static const int two[] = {1, 2, 3, 4, 5, 6, 7, 8};
  return two[n & 7] * 10;
}
static int chosen = -1, rounds;
static volatile int beaten, one = 1;

APART static int in_function(void) {
  static const int steps[] = {10, 20, 30};
  int sum = 0;
  for (int i = 0; i < COUNT(steps); i++) sum += steps[i];
  return sum * one;
}
APART static int header(void) { return costs[COUNT(costs) - one]; }
APART static int pick(void) {
  static const int slots[] = {7, 8, 9};
  if (chosen < 0) chosen = COUNT(slots) - one;
  return slots[chosen];
}
APART static void write_names(char *to) {
  *to = 0;
  for (int i = 0; i < COUNT(names); i++) strcat(to, names[i]);
}
APART static int cells(void) {
  int sum = 0;
  for (int i = 0; i < COUNT(grid); i++) sum += grid[i][0] * grid[i][1];
  return sum * one;
}
APART static int beat(void) {
  int sum = 0;
  for (int i = 0; i < COUNT(beats); i++) {
    sum += beats[i];
    usleep(50000);
  }
  return sum * one;
}
static void *beating(void *none) {
  for (;;) beaten = beat();
  return none;
}
APART static int hold(void) { return holder[1] + levels[1]; }

APART static int sides(int n) { return left(n) / 9 + right(n) / 99 + 1; }

int main(void) {
  pthread_t thread;
  pthread_create(&thread, 0, beating, 0);
  for (int tick = 1;; tick++) {
    char all[100], what[100];
    write_names(all);
    int size = title_size(what);
    printf("tick=%d pid=%d in=%d header=%d more=%d names=%s title=%s%d cells=%d pick=%d beat=%d hold=%d sides=%d rounds=%d\n", tick, getpid(),
           in_function(), header(), more(), all, what, size, cells(), pick(), beaten, hold(), sides(tick), ++rounds);
    fflush(stdout);
    usleep(20000);
  }
}
