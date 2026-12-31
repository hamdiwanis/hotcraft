#ifndef GET
#define GET get_one
#endif
#ifndef EACH
#define EACH
#endif
static EACH int count = 10;

static int value() { return count + 1; }
extern "C" int GET() { return value(); }
