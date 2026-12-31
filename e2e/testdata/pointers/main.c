#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

struct ops {
  int (*fn)(int);
  int n;
};
struct box {
  const int *in;
};
struct __attribute__((packed)) tight {
  char kind;
  const int *in;
};

static int twice(int n) { return 2 * n; }
static const struct ops table = {twice, 1};
static const int boxed[2] = {1, 1};
static const int passed = 1;
static const int own = 1;
static const int packed[2] = {1, 1};
static const int tagged[2] = {1, 1};

static const struct ops *registered;
static struct box *box;
static struct tight *tight;
static uintptr_t *value;
static _Thread_local const int *mine;
static volatile int shown, owned;

static void show(const int *p) { shown = *p; }
static void step(void) { show(&passed); }
static void keep(const int *p) { mine = p; }
static void begin(void) { keep(&own); }
static void look(void) { owned = *mine; }

static void *worker(void *arg) {
  for (begin();; usleep(1000)) {
    step();
    look();
  }
  return arg;
}

static void setup(void) {
  pthread_t thread;
  registered = &table;
  box = malloc(sizeof *box);
  box->in = &boxed[1];
  tight = malloc(sizeof *tight);
  tight->in = &packed[1];
  value = malloc(sizeof *value);
  *value = (uintptr_t)&tagged[1] | (uintptr_t)0xfffb << 48;
  pthread_create(&thread, 0, worker, 0);
}

static int untag(void) { return *(const int *)(*value & (uintptr_t)-1 >> 16); }
static int use(void) { return registered->fn(registered->n); }

int main(void) {
  setup();
  for (int tick = 1;; tick++) {
    usleep(20000);
    printf("tick=%d pid=%d use=%d box=%d shown=%d own=%d packed=%d tagged=%d\n", tick, getpid(), use(), *box->in, shown, owned, *tight->in, untag());
    fflush(stdout);
  }
}
