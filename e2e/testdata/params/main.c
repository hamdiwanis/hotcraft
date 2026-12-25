#include <pthread.h>
#include <setjmp.h>
#include <stdio.h>
#include <unistd.h>
#include "step.h"

int step(int n) { return n + 1; }
static int down(int n) { return n ? down(n - 1) : 7; }
static int twice(int n) { return 2 * n; }
static int (*handler)(int) = twice;
static int half(int n) { return n / 2; }
static int by_call(int (*f)(int), int n) { return f(n); }
static int outer(void) { return step(10) + by_call(half, 0); }

static volatile int kept;
static void *keep(void *arg) {
  jmp_buf here;
  if (setjmp(here)) return arg;
  for (;; usleep(5000)) kept = step(1) + 0;
}

int main(void) {
  pthread_t thread;
  pthread_create(&thread, 0, keep, 0);
  for (int tick = 1;; tick++) {
    printf("tick=%d pid=%d step=%d outer=%d other=%d kept=%d down=%d handler=%d\n", tick, getpid(), step(1), outer(), other(), kept, down(3), handler(4));
    fflush(stdout);
    usleep(20000);
  }
}
