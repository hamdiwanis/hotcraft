#include "app.h"
#include <cstring>
#include <stdexcept>

static int counter = 500; // main.cpp has one too

int other_bump() {
	counter += 1;
	return counter;
}

int other_scaled() { return scale(7); }

int Square::area() const { return side * side; }

struct Guard {
	int *n;
	~Guard() { *n += 1; }
};

int risky(int x) {
	std::string big = "a string too long for the small buffer " + std::to_string(x);
	if (x % 2) throw std::runtime_error("odd");
	return x;
}

int guarded(int x) {
	int unwound = 0;
	try {
		Guard g{&unwound};
		return risky(x);
	} catch (const std::exception &e) {
		return -(int)strlen(e.what()) * 10 - unwound;
	}
}
