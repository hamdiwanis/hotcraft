#define _XOPEN_SOURCE 700
#define _DARWIN_C_SOURCE
#include "rows.h"
#include "tables.h"
#include <cstdio>
#include <cstdlib>
#include <thread>
#include <ucontext.h>
#include <unistd.h>

struct Game {
	const int *level, *prices;
};

static volatile int waved, lived, given, stepped, one = 1;

static int draw(const int *level) { return *level; }

static int cost(const Game *g) { return g->prices[one - 1]; }

static void *waving(void *) {
	const int *mine = wave_list();
	for (;;) {
		waved = mine[one];
		usleep(1000);
	}
}

static void live(const int *mine) {
	for (;;) {
		lived = mine[one];
		usleep(1000);
	}
}

static void living() {
	live(lives_list());
	std::abort();
}

static void give() {
	const int *mine = bonus_list();
	for (int i = 0; i < 20; i++) {
		given = mine[one];
		usleep(1000);
	}
}

static void giving() {
	for (;;) give();
}

static const int *chosen = choice_list();

static ucontext_t home, away;

static void stepping() {
	const int *mine = step_list();
	for (;;) {
		stepped = mine[one];
		swapcontext(&away, &home);
	}
}

int main() {
	const int *level = first_level();
	Game game = {level, price_list()};
	const char *title = title_of();
	pthread_t t;
	pthread_create(&t, nullptr, waving, nullptr);
	pthread_create(&t, nullptr, counting, nullptr);
	std::thread(living).detach();
	std::thread(giving).detach();
	getcontext(&away);
	away.uc_stack.ss_sp = std::malloc(65536);
	away.uc_stack.ss_size = 65536;
	makecontext(&away, stepping, 0);
	for (;;) {
		swapcontext(&home, &away);
		std::printf("pid=%d level=%d cost=%d title=%s wave=%d lives=%d bonus=%d step=%d row=%d choice=%d\n", int(getpid()), draw(level), cost(&game), title, waved, lived, given, stepped, row, chosen[1]);
		std::fflush(stdout);
		usleep(4000);
	}
}
