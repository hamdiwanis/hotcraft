#include <cstdio>
#include <unistd.h>

int scaled();
int user();
int other();

int main() {
  for (int tick = 1;; tick++) {
    std::printf("tick=%d user=%d other=%d scaled=%d\n", tick, user(), other(), scaled());
    std::fflush(stdout);
    usleep(5000);
  }
}
