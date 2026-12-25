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
