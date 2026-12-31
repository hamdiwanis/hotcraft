extern "C" int host();
extern const int limits[2];
int g();
extern "C" int f() { return host() + 10000 * g() + 100000 * limits[1]; }
