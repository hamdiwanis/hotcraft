#include "game.h"
#include <cstdarg>

Game game;
static int left = 0;

static int bonus(float height) { return height > 1.5f ? 10 : 1; }

int jump(Game &g, float height) {
	g.points += bonus(height);
	return g.points;
}

void relay() {
	game.hurt();
	game.lives += 1;
}

int points() { return game.points; }

int count_down(int n) { return n ? count_down(n - 1) : 0; }

int sum(int n, ...) {
	va_list ap;
	va_start(ap, n);
	double total = 0;
	while (n--) total += va_arg(ap, double);
	va_end(ap);
	return (int)total;
}

int many(int a, int b, int c, int d, int e, int f, int g, double h, int i) { return a + b + c + d + e + f + g + (int)h + i; }

int throws(int x) {
	if (x) throw std::runtime_error("no");
	return x;
}

static int thrown() { return throws(1); }

static void gives_up() { thrown(); }

int catches(int x) {
	try {
		gives_up();
		return 0;
	} catch (const std::exception &) {
		return x;
	}
}

static int more() { return left-- > 0; }

void drain() {
	do left--;
	while (more());
}

int Beep::play(int volume) { return volume * 2; }

int unused() { return 1; }
