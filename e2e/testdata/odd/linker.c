#include "odd.h"

static int low(void) { return 10; }
static int high(void) { return 20; }
#ifdef __APPLE__
static int chosen(void) { return low() + 0 * high(); }
int placed(void) { return 100; }
#else
static int (*pick(void))(void) { return low; }
static int chosen(void) __attribute__((ifunc("pick")));
int unused(void) { return high(); }
__attribute__((section(".text.mine"))) int placed(void) { return 100; }
__attribute__((section(".text.mine"))) int beside(void) { return 200; }
#endif
int picked(void) { return chosen(); }
