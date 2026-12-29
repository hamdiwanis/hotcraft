int g();
extern "C" int f() { return 1000 + g(); }
