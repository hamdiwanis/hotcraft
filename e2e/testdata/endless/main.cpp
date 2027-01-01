#include <atomic>
#include <coroutine>
#include <cstdio>
#include <thread>
#include <unistd.h>

static std::atomic<int> step, bad;

struct Now {
	struct promise_type {
		Now get_return_object() { return {}; }
		std::suspend_never initial_suspend() noexcept { return {}; }
		std::suspend_never final_suspend() noexcept { return {}; }
		void return_void() {}
		void unhandled_exception() {}
	};
};

static Now run() {
	int by = 1;
	int *self = &by;
	for (;;) {
		bad += self != &by;
		step = by;
		usleep(1000);
	}
	co_return;
}

int main() {
	std::thread([] { run(); }).detach();
	for (int tick = 0; tick < 1000000; tick++) {
		usleep(5000);
		printf("tick=%d step=%d bad=%d pid=%d\n", tick, (int)step, (int)bad, (int)getpid());
		fflush(stdout);
	}
}
