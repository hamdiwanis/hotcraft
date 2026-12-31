#include "app.h"
#include <atomic>
#include <cstdio>
#include <csignal>
#include <cstdlib>
#include <functional>
#include <thread>
#include <unistd.h>
#include <vector>

static int counter = 0; // other.cpp has one too
int total = 1000;
thread_local int tls_calls = 0;
static const int table[4] = {10, 20, 30, 40};
Pair pair = {1, 2};

int step(int x) {
	static int calls = 0;
	calls++;
	tls_calls++;
	counter += 1;
	total += x;
	return calls;
}

const char *label() { return "v1"; }

int twice(int x) { return x * 2; }

int lookup(int i) { return table[i & 3]; }

double ratio() { return 0.5; }

// EXTRA

int extra() { return 0; }

std::atomic<long> hot_calls{0};
std::atomic<bool> stop{false};
std::atomic<int> bad{0};

std::function<int(int)> make_callback(int base) {
	// LAMBDAS
	return [base](int x) { return base + x; };
}

// Takes no signals at all, as many libraries' threads do.
static void deaf() {
	sigset_t all;
	sigfillset(&all);
	pthread_sigmask(SIG_SETMASK, &all, nullptr);
	while (!stop) usleep(1000);
}

static void worker() {
	for (long n = 0; !stop; n++) {
		int r = hots[n & 63](1000);
		if (r <= 1000 || r > 2000) bad++;
		if ((n & 1023) == 0) hot_calls += 1024;
	}
}

void slow_quit(int sig) {
	usleep(200000);
	signal(sig, SIG_DFL);
	raise(sig);
}

void on_term(int) { unlink(getenv("ASKS")); }

int main(int argc, char **argv) {
	int workers = argc > 1 ? atoi(argv[1]) : 0;
	std::vector<std::thread> ts;
	for (int i = 0; i < workers; i++) ts.emplace_back(worker);
	if (getenv("DEAF")) ts.emplace_back(deaf);
	if (getenv("STUBBORN")) signal(SIGTERM, SIG_IGN);
	if (getenv("ASKS")) signal(SIGTERM, on_term);
	if (getenv("SLOWQUIT")) signal(SIGQUIT, slow_quit);
	Shape *shape = new Square;
	std::function<int(int)> callback = make_callback(600);
	int (*fp)(int) = &twice;
	for (int tick = 1; tick < 100000; tick++) {
		int calls = step(1);
		printf("tick=%d pid=%d calls=%d counter=%d total=%d tls=%d other=%d scaled=%d label=%s area=%d twice=%d "
		       "lookup=%d ratio=%.2f guarded=%d/%d extra=%d c=%d/%s callback=%d bad=%d\n",
		       tick, (int)getpid(), calls, counter, total, tls_calls, other_bump(), other_scaled(), label(), shape->area(), fp(5),
		       lookup(1), ratio(), guarded(2), guarded(3), extra(), c_next(), c_name(), callback(6), bad.load());
		fflush(stdout);
		usleep(5000);
		if (getenv("TICKS") && tick >= atoi(getenv("TICKS"))) break;
	}
	stop = true;
	for (auto &t : ts) t.join();
	printf("bye hot_calls=%ld bad=%d\n", hot_calls.load(), bad.load());
}
