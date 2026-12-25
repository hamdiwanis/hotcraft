#include "held.h"
#include <cstdio>
#include <thread>
#include <unistd.h>

std::atomic<int> built{0}, gone{0};
int computed(int n) { return n; }

static thread_local int existing = 5;
int next() {
	static int calls = 0;
	return ++existing + calls;
}

// GLOBALS

long work(int id) { return id; }

static std::atomic<long> seen[3];
static std::atomic<bool> stop{false};

static void worker(int id) {
	while (!stop) {
		seen[id] = work(id);
		usleep(1000);
	}
}

int main() {
	std::thread a(worker, 0), b(worker, 1);
	for (int tick = 1; tick < 100000; tick++) {
		std::thread([] { work(2), seen[2] = work(2); }).join();
		printf("tick=%d a=%ld b=%ld c=%ld other=%d c_file=%d next=%d built=%d gone=%d\n", tick, seen[0].load(), seen[1].load(), seen[2].load(), from_other(),
		       from_c(), next(), built.load(), gone.load());
		fflush(stdout);
		usleep(10000);
	}
	stop = true;
	a.join(), b.join();
}
