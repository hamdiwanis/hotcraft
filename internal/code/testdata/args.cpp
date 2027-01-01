struct Point { float x, y; float len() const { return x * x + y * y; } };
struct Big { long a, b, c; };
struct Two { long a; double b; };
struct Four { int v[4]; };
struct Box { float x, y, w, h; };
using Row = double __attribute__((vector_size(32)));
extern "C" {
int sink(...);
int plain(int a, char b, short c, long d, bool e, unsigned char f) { return a + b + c + d + e + f; }
int stacked(int a, int b, int c, int d, int e, int f, int g, int h, int i, int j) { return a + b + c + d + e + f + g + h + i + j; }
long whole(Big b, int n) { return b.a + b.c + n; }
void spoil(Big b) { b.a = 1; sink(b.a); }
void lend(Big b) { sink(&b); }
double floats(float a, double b, Point p, int *n) { return a + b + p.x + p.y + *n; }
double pair(Two t) { return t.a + t.b; }
void store(int *p, int n) { *p = n; }
int changed(int n) { int s = 0; while (n) { s += n; n--; } return s; }
int passed(int n) { sink(&n); return n; }
int element(Four f, int i) { f.v[i] = 1; return f.v[0]; }
float method(Point p) { return p.len(); }
float box(Box b, int n) { sink(n); return b.x + b.h; }
int none() { return sink(1); }
int large(int a) { char b[20000]; sink(b); return a; }
int array(int a) { int b[4]; for (int i = 0; i < 4; i++) b[i] = a; return b[a & 3]; }
int early(int a) { if (a) return sink(a); sink(1, 2); return a; }
Big result(int a) { Big r; r.a = a; return r; }
int variadic(const char *f, ...) { __builtin_va_list l; __builtin_va_start(l, f); int r = __builtin_va_arg(l, int); __builtin_va_end(l); return r; }
double convert(float a, double b, int n) { return a * b + n + __builtin_sqrt(b) + (a < b ? 1 : 0); }
#ifdef __AVX__
double row(Row r, double b) { return r[3] + b; }
#endif
}
