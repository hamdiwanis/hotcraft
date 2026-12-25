#include "track.h"
#include <chrono>
#include <thread>
#include <unistd.h>

static int calls = 0;
int counted() { return ++calls; }
int triple(int n) { return n * 3; }
int nested(int n) { return triple(n); }

static Track first("first", counted());
static std::vector<int> primes{2, 3, 5};
Track second("second", 2);

// GLOBALS

int value() { return 0; }

std::string text() { return first.name + second.name; }

int main(int, char **argv) {
	std::string at = argv[0];
	setenv("NOTES", (at + ".notes").c_str(), 1);
	for (int tick = 1; access((at + ".quit").c_str(), F_OK); tick++) {
		std::printf("tick=%d pid=%d value=%d text=%s other=%d primes=%zu\n", tick, (int)getpid(), value(), text().c_str(), from_other(), primes.size());
		std::fflush(stdout);
		std::this_thread::sleep_for(std::chrono::milliseconds(10));
	}
}
