#ifndef GET
#define GET get_one
#endif
static int count = 10;

static int value() { return count + 1; }
extern "C" int GET() { return value(); }
