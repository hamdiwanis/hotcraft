#include "game.h"
#include <stdio.h>
#include <unistd.h>

static int (*hooks[])(int) = {hook};

void engine(void) {
  for (;;) {
    printf("pid=%d step=%d hook=%d\n", (int)getpid(), step(1), hooks[0](1));
    fflush(stdout);
    usleep(4000);
  }
}
