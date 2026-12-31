#include <atomic>
#include <cassert>
#include <csetjmp>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <stdexcept>
#include <string>
#include <sys/wait.h>
#include <thread>
#include <unistd.h>
#include <vector>

struct Pair {
	int a;
	double b;
};

struct Big {
	long v[4];
};

struct Guard {
	int *open;
	explicit Guard(int *n) : open(n) { ++*open; }
	~Guard() { --*open; }
};

static int counter, opened, lines, side_runs;
static std::atomic<int> side_ticks;
static std::mutex mutex;

int args(int a, double b, const char *name, Pair p, Big big, char c, float f, long g, int h, int i) {
	int sum = a + (int)b + name[0] + p.a + (int)p.b + (int)big.v[3] + c + (int)f + (int)g + h + i;
	counter++;
	return sum;
}

struct Shape {
	int size;
	std::string name;
	int grow(int by) {
		std::vector<int> steps(4, by);
		std::string label = name + " is a long enough name to be on the heap";
		size += steps[3];
		return size + (int)label.size();
	}
};

int depth(int n) {
	int here = n;
	return n <= 0 ? 0 : 1 + depth(here - 1);
}

int ratio(int a, int b) {
	return a / b;
}

int length(const char *text) {
	return (int)strlen(text);
}

int checked(int n) {
	assert(n < 8);
	return n;
}

int thrower(int n) {
	if (n == 8) throw std::runtime_error("eight");
	return n;
}

int guarded(int n) {
	Guard g(&opened);
	return n + opened;
}

int locked(int n) {
	std::lock_guard<std::mutex> l(mutex);
	return n;
}

int countdown(int n) {
	int sum = 0;
	while (n > 0) sum += n--;
	return sum;
}

void note(int n) {
	n++;
	lines += n - 1;
}

static std::string owner;

void hand_over(std::string name) {
	owner = std::move(name);
}

Pair both(int n) {
	Pair p = {n, n * 2.0};
	return p;
}

const char *title() {
	return "one";
}

void side(int step) {
	side_runs++;
	side_ticks += step;
}

static void side_loop() {
	bool busy = getenv("BUSY");
	for (;;) {
		side(1);
		if (!busy) usleep(2000);
	}
}

static sigjmp_buf rescue;
static int rescued;

static void on_segv(int) {
	siglongjmp(rescue, 1);
}

static void on_term(int) {
	*(volatile int *)24 = 1;
}

static int divisor() {
	const char *file = getenv("ZERO");
	return file && !access(file, F_OK) ? 0 : 2;
}

static int child_dies() {
	pid_t pid = fork();
#ifdef __APPLE__ // siglongjmp without a place to go to ends in the handler again there, forever
	if (!pid) signal(SIGSEGV, SIG_DFL);
#endif
	if (!pid) *(volatile int *)16 = 1;
	int status = 0;
	waitpid(pid, &status, 0);
	return WTERMSIG(status);
}

int main() {
	if (getenv("HANDLER")) signal(SIGSEGV, on_segv);
	if (getenv("CLUMSY")) signal(SIGTERM, on_term);
	static char small[16384];
	stack_t stack = {};
	stack.ss_sp = small;
	stack.ss_size = sizeof small;
	if (getenv("SMALL")) sigaltstack(&stack, nullptr);
	int child = getenv("CHILD") ? child_dies() : 0;
	std::thread t(side_loop);
	Shape shape = {0, "shape"};
	Big big = {{1, 2, 3, 4}};
	const char *text = "seven!!";
	for (int tick = 1;; tick++) {
		int sum = 0;
		if (!sigsetjmp(rescue, 1)) sum = args(1, 2.5, "A", {10, 20.5}, big, 'B', 3.5f, 100, 200, 300);
		else rescued++;
		int label = shape.grow(1) - shape.size;
		int deep = depth(20);
		int quot = ratio(84, divisor());
		int len = length(text);
		int seven = checked(len);
		int same = thrower(seven);
		int held = guarded(seven);
		int lock = locked(seven);
		int count = countdown(4);
		note(1);
		hand_over("somebody");
		Pair p = both(seven);
		printf("tick=%d pid=%d sum=%d counter=%d size=%d label=%d deep=%d quot=%d len=%d seven=%d same=%d held=%d opened=%d lock=%d count=%d lines=%d both=%g title=%s side=%d runs=%d rescued=%d child=%d owner=%s\n",
			tick, getpid(), sum, counter, shape.size, label, deep, quot, len, seven, same, held, opened, lock, count, lines, p.a + p.b, title(), side_ticks.load(), side_runs, rescued, child, owner.c_str());
		fflush(stdout);
		usleep(4000);
	}
}
