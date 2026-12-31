struct Owner { int *p; Owner(const Owner &); ~Owner(); };
struct Holder { int n; Owner o; };
struct Plain { long a, b, c; };
struct Rect { double x, y, w, h; };
struct Point { float x, y; float len() const { return x + y; } };
typedef const int number;
class Shape {
public:
	void move(int by);
	Point where(int n);
	int kept;
};
namespace space {
void nothing(int a, Point p) {
	a++;
}
number *pointer(Rect r) { return 0; }
}
void Shape::move(int by) {
	kept += by;
}
Point Shape::where(int n) { return Point(); }
extern "C" int scalar(const char *s) { return 1; }
static void local(Plain p) {}
void owner(int n, Owner o) {}
void holder(Holder h) { local(Plain()); }
template <typename T> T twice(T t) { return t + t; }
int use() { return twice(1) + (int)Point().len(); }
int makes(int a) { if (a > 1) { struct Local { int n; int get(int by) { return n + by; } } l{a}; return l.get(1); } return 0; }
inline int lambda(int a) { { auto f = [a](int x) { return x + a; }; return f(3); } }
int uses() { return lambda(1); }
