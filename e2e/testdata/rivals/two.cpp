#ifndef GET
#define GET get_two
#endif
static int value() { return 1; }
extern "C" int GET() { return value(); }
