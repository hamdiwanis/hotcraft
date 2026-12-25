#include <coroutine>
#include <cstdio>
#include <functional>
#include <unistd.h>

struct Gen {
	struct promise_type {
		int v = 0;
		Gen get_return_object() { return {std::coroutine_handle<promise_type>::from_promise(*this)}; }
		std::suspend_always initial_suspend() noexcept { return {}; }
		std::suspend_always final_suspend() noexcept { return {}; }
		std::suspend_always yield_value(int x) { v = x; return {}; }
		void return_void() {}
		void unhandled_exception() {}
	};
	std::coroutine_handle<promise_type> h;
	int next() { h.resume(); return h.promise().v; }
};

Gen count(int from) {
	for (int i = 0;; i++) co_yield from + i;
}

struct Pair { Gen a, b; };

Pair start() {
	// START
	auto twice = [](int by) -> Gen { for (int i = 0;; i++) co_yield by * i; };
	return {count(1000), twice(2)};
}

int scale(int x) { return x; }

int main() {
	Pair p = start();
	for (int tick = 0; tick < 1000000; tick++) {
		printf("tick=%d count=%d twice=%d\n", tick, scale(p.a.next()), p.b.next());
		fflush(stdout);
		usleep(5000);
	}
}
