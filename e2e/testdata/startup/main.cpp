// Startup code, and objects that are destroyed at exit: what real programs
// have around the function you edit.
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <iostream>
#include <map>
#include <thread>

#include "shared.h"
#include "unguarded.h"

// As in the fmt library. From here on, gcc keeps strings in sections named
// after the first function that uses them.
#if defined(__GNUC__) && !defined(__clang__)
#pragma GCC push_options
#pragma GCC optimize("Og")
#pragma GCC pop_options
#endif

const char *direction(bool up) { return up ? "up" : "down"; }

const char *word() { return "up"; }

// The startup functions of these get numbers that depend on the strings
// before them.
std::vector<int> numbers{1, 2, 3};
std::vector<double> halves{0.5};
std::map<int, std::string> names{{1, "one"}};
std::string title = "title";
static std::vector<std::string> list{"a", "b"};

static void bye() {}

// A static with a destructor is registered for exit on first use.
std::string lookup(int n) {
	static const std::map<int, std::string> table{{0, "zero"}, {1, "one"}};
	static int registered = std::atexit(bye); // glibc links atexit into the program
	return table.at(hidden(n) % 2 * Unguarded().one) + "/" + std::to_string(twice(n % 2) + registered);
}

int main() {
	for (int tick = 1;; tick++) {
		std::printf("tick=%d word=%s dir=%s lookup=%s other=%s n=%zu\n", tick, word(), direction(tick < 0), lookup(1).c_str(), other(1).c_str(),
			    numbers.size() + halves.size() + names.size() + title.size() + list.size());
		std::fflush(stdout);
		std::this_thread::sleep_for(std::chrono::milliseconds(20));
	}
}
