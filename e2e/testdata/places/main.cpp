#include <cstdint>
#include <cstdio>
#include <new>
#include <unistd.h>

struct Vec { float v[4]; };
enum State { IDLE, BUSY, GONE };
struct Config { int limit; };
struct Shared { static constexpr int table[2] = {1, 2}; };

alignas(64) static char arena[256];
static size_t used = 4;
template <class T> static T *make() {
  used = (used + alignof(T) - 1) / alignof(T) * alignof(T);
  T *p = new (arena + used) T();
  used += sizeof(T);
  return p;
}

static Vec *vec;
static State state = GONE;
static const Config config = {6};
static int hits = 40;
static thread_local int depth = 50;

static int call(int n) { return n; }
static int (*held)(int) = call;

static int check() { return 0; }
static int bump() { return 0; }
static int sum(const int *p) { return p[0] + p[1]; }

int main() {
  vec = make<Vec>();
  for (int tick = 1;; tick++) {
    std::printf("tick=%d check=%d bump=%d gone=%d limit=%d hits=%d depth=%d sum=%d called=%d\n", tick, check(), bump(), state == GONE, config.limit, hits, depth, sum(Shared::table), held(8));
    std::fflush(stdout);
    usleep(5000);
  }
}
