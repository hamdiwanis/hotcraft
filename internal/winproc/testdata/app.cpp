#include <windows.h>
#include <atomic>
#include <cstdio>
#include <cstdlib>
#include <stdexcept>
#include <string>
#include <thread>

int twice(int);
int count_of_other();

struct Shape {
	virtual ~Shape() {}
	virtual int area() { return 10; }
};
struct Square : Shape {
	int area() override { return 20; }
};
struct Broken : std::runtime_error {
	using std::runtime_error::runtime_error;
};
struct Named {
	std::string name;
	Named(const char *n) : name(n) { printf("made %s\n", n); }
};

int total;
static int calls;
thread_local int mine = 100;

static int helper(int x) { return x + 1; }

static int step(int n) {
	static int steps;
	static Named log("log");
	steps++, calls++, total += n;
	return helper(steps) * 1;
}

static const char *text() { return "before"; }

static int thrown(int n) {
	if (n % 2) throw Broken("odd");
	return n;
}

static int caught(int n) {
	try {
		return thrown(n);
	} catch (const std::exception &e) {
		return -(int)strlen(e.what());
	}
}

static std::string letters(int n) {
	char b[16];
	snprintf(b, sizeof b, "%d", n);
	return std::string(b) + "!";
}

static int by_lambda(int n) {
	auto f = [n](int x) { return x + n; };
	auto g = [&f](int x) { return f(x) + 10; };
	return g(1) - n;
}

static int on_thread() { return mine += 1; }

int quick(int n) { return n * 2 - n * 2 + 1; }

static std::atomic<long long> looped;
static std::atomic<bool> wrong;
static void loop() {
	for (;;) {
		int v = quick((int)looped++);
		if (v != 1 && v != 2) wrong = true;
	}
}

int main() {
	setvbuf(stdout, nullptr, _IONBF, 0);
	SetErrorMode(SEM_NOGPFAULTERRORBOX);
	for (int i = 0; i < 3; i++) std::thread(loop).detach();
	Shape *shape = new Square;
	int (*pointer)(int) = step;
	for (int n = 1;; n++) {
		int s = pointer(1), a = shape->area(), c = caught(n), t = on_thread(), w = twice(n);
		printf("n=%d step=%d calls=%d total=%d area=%d caught=%d mine=%d twice=%d other=%d text=%s lambda=%d looped=%d wrong=%d\n",
			n, s, calls, total, a, c, t, w - 2 * n, count_of_other(), text(), by_lambda(n) + (int)letters(7).size() - 2, looped > 0, (int)wrong);
		Sleep(20);
	}
}
