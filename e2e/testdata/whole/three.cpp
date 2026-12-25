#include "whole.h"
#include <map>

static std::map<std::string, int> words{{"a", 1}, {"b", 2}};
static int noted = note("three");
extern const int sizes[3] = {7, 8, 9};
thread_local int per_thread = 40;

static int plus(int n) { return n + 1; }
static int twice(int n) { return n * 2; }
static int (*const steps[])(int) = {plus, twice};

int third() {
	int n = level + noted + (int)words.size() + ++per_thread;
	for (auto step : steps) n = step(n);
	return n;
}

std::function<int(int)> adder(int n) {
	// LAMBDAS
	return [n](int x) { return x + n; };
}

// MORE THREE
