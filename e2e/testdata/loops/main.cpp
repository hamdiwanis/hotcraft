#include <atomic>
#include <csignal>
#include <cstdio>
#include <thread>
#include <unistd.h>

static std::atomic<int> runs, works, asks, slows, dives, stays, leaves;
static int input[2];

const char *label() { return "v1"; }

static void print() {
	for (;;) {
		printf("pid=%d label=%s runs=%d works=%d asks=%d slows=%d dives=%d stays=%d\n", (int)getpid(), label(), runs.load(), works.load(), asks.load(), slows.load(), dives.load(), stays.load());
		fflush(stdout);
		usleep(5000);
	}
}

static void nap() { usleep(10000); }

// Waits for work that never comes.
static void worker() {
	int working = 1;
	for (;;) {
		works = working;
		pause();
	}
}

// Waits for input, and ends with it.
static char ask() {
	char c = 0;
	asks = 1;
	while (read(input[0], &c, 1) != 1) {}
	return c;
}

static void slow() {
	for (int i = 0; i < 200; i++) nap();
	slows = 1;
}

// The first call goes on, and calls itself.
static void dive(int depth) {
	dives = 1;
	for (int i = 0; depth == 0 || i < 10; i++) {
		if (depth == 0) dive(1);
		nap();
	}
}

static void stay() {
	stays = 1;
	for (int was = leaves; was == leaves;) nap();
}

static void run() {
	int running = 1;
	for (;;) {
		runs = running;
		nap();
	}
}

int main() {
	if (pipe(input)) return 1;
	signal(SIGUSR1, [](int) { (void)!write(input[1], "x", 1); });
	signal(SIGUSR2, [](int) { leaves++; });
	std::thread(print).detach();
	std::thread(worker).detach();
	std::thread([] { for (;;) ask(); }).detach();
	std::thread([] { for (;;) slow(); }).detach();
	std::thread([] { for (;;) stay(); }).detach();
	std::thread(dive, 0).detach();
	run();
}
