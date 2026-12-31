#include "shared.h"
#include <stdexcept>

static int counter = 500; // main.cpp has one too
static thread_local int own_tls = 40;
int engine_total = 1000;
thread_local int engine_tls = 0;

int engine_tick() {
	static int calls = 0;
	calls++;
	counter += 1;
	engine_total += 1;
	engine_tls++;
	own_tls++;
	return counter * 1;
}

int engine_total_seen() { return engine_total * 1; }

int engine_tls_seen() { return own_tls * 1000 + engine_tls; }

int engine_risky(int x) {
	std::string big = "a string too long for the small buffer " + std::to_string(x);
	if (x % 2) throw std::runtime_error("odd");
	return x;
}

int engine_guarded(int x) {
	try {
		return engine_risky(x);
	} catch (const std::exception &e) {
		return -(int)std::string(e.what()).size() * 10;
	}
}

int engine_press() { return 1; }

int engine_scaled() { return scale(7); }

int engine_tally() { return ++tally(); }

struct Square : Shape {
	int area() const override { return side * side; }
};

Shape *engine_shape() { return new Square; }

const char *engine_common() { return common_name(); }
