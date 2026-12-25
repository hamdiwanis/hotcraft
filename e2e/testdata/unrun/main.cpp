#include "shared.h"
#include <atomic>
#include <csignal>
#include <cstdio>
#include <thread>
#include <unistd.h>

int colour;
static int points, clicks;
static std::atomic<int> beats{0};
static volatile sig_atomic_t button, none;

__attribute__((noinline)) void theme() { colour = 1; }

int twice(int x) { return x * 2 + none; }

inline __attribute__((always_inline)) int bias(int x) { return x + 1; }

int (*picked)(int) = bias;

__attribute__((noinline)) void step() { points = bias(twice(3)); }

__attribute__((noinline)) void bonus(int by) { points += by; }

__attribute__((noinline)) void click() {
	clicks += pressed();
	bonus(100);
}

static void worker() {
	for (;;) {
		beats += 1;
		usleep(1000);
	}
}

int main() {
	std::signal(SIGUSR1, [](int) { button = 1; });
	theme();
	std::thread(worker).detach();
	for (;;) {
		step();
		if (button) {
			button = 0;
			click();
		}
		std::printf("pid=%d colour=%d points=%d shade=%d clicks=%d beats=%d\n", int(getpid()), colour, points, shade(), clicks, beats.load());
		std::fflush(stdout);
		usleep(20000);
	}
}
