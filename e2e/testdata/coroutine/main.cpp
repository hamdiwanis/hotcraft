#include <coroutine>
#include <cstdio>
#include <unistd.h>

struct Numbers {
	struct promise_type {
		int value = 0;
		Numbers get_return_object() { return {std::coroutine_handle<promise_type>::from_promise(*this)}; }
		std::suspend_always initial_suspend() { return {}; }
		std::suspend_always final_suspend() noexcept { return {}; }
		std::suspend_always yield_value(int x) {
			value = x;
			return {};
		}
		void return_void() {}
		void unhandled_exception() {}
	};
	std::coroutine_handle<promise_type> handle;
	int next() {
		handle.resume();
		return handle.promise().value;
	}
};

__attribute__((noinline)) static int step(int x) { return x + 1; }
__attribute__((noinline)) static int shown(int x) { return x; }

Numbers count() {
	int n = 0;
	for (;;) {
		n = step(n);
		co_yield shown(n);
	}
}

static Numbers numbers = count();

__attribute__((noinline)) static int tag() { return 1; }

int main() {
	for (int tick = 1; tick < 100000; tick++) {
		printf("tick=%d pid=%d counter=%d tag=%d\n", tick, (int)getpid(), numbers.next(), tag());
		fflush(stdout);
		usleep(5000);
	}
}
