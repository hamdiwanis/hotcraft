#include <stdio.h>
#include <unistd.h>

int first();
struct Timer {
  int stop() { return 10; }
};
struct Node {
  int a, b;
  void clear() { a = b = 0; }
};

static int mine() {
  Node node;
  node.clear();
  return Timer().stop() + node.a;
}

int main(int argc, char **argv) {
  if (argc > 1 && chdir(argv[1])) return 1;
  for (int tick = 1; access("quit", F_OK); tick++) {
    printf("tick=%d mine=%d first=%d\n", tick, mine(), first());
    fflush(stdout);
    usleep(5000);
  }
}
