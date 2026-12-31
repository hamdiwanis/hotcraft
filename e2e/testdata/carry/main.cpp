#include "carry.h"
#include "hotcraft.h"
#include <cstdio>
#include <cstdlib>
#include <new>
#include <pthread.h>
#include <sys/mman.h>
#include <unistd.h>

using game::Game;
using game::Hero;

HOTCRAFT_CARRIES(Game);
HOTCRAFT_CARRIES(Hero);
HOTCRAFT_CARRIES(game::Slime);
HOTCRAFT_CARRIES(game::Shape);

static Game world;
Hero constant = {7};
#ifdef REFUSED
struct Twin {
	int near;
};
HOTCRAFT_CARRIES(Twin);
static Twin twin;
static Game spare[2];
Hero *pointer = &constant;

int use(int n) { return twin.near + spare[n].score; }
#endif
static Hero *heap;
static game::Shape *shape;

game::Game::~Game() {
	if (!hero.self) return;
	if (hero.self != &hero) abort();
	printf("destroyed=1\n");
}

static Hero &local() {
	static Hero h = {(int)strtol("30", nullptr, 10)};
	return h;
}

static bool there(const char *name) { return access(name, F_OK) == 0; }

struct Saved {
	int lives, x;
};
static Saved saved[4];
static std::vector<int> slimes;
static std::vector<game::Coin> coins;
static int score, hooks, failed;

static Saved save(const Hero &h) { return {h.lives, h.x}; }

static void load(Hero &h, const Saved &s) {
	new (&h) Hero;
	h.lives = s.lives;
	h.x = s.x;
	h.self = &h;
}

HOTCRAFT_BEFORE_PATCH(save) {
	if (!hotcraft_changed(patch, "game::Hero")) return;
	saved[0] = save(world.hero);
	saved[1] = save(constant);
	saved[2] = save(*heap);
	saved[3] = save(local());
	delete heap;
	slimes.clear();
	for (auto &s : world.slimes) slimes.push_back(s.hp);
	world.slimes = std::vector<game::Slime>();
	coins = world.coins;
	score = world.score;
	if (there("trap")) fclose(fopen("busy", "w")), usleep(100000);
}

HOTCRAFT_AFTER_PATCH(load) {
	if (hotcraft_changed(patch, "game::Shape") && !patch->failed) shape = new game::Shape;
	if (!hotcraft_changed(patch, "game::Hero")) return;
	hooks++;
	failed += patch->failed;
	if (!patch->failed && hotcraft_changed(patch, "game::Game")) new (&world) Game;
	load(world.hero, saved[0]);
	load(constant, saved[1]);
	load(*(heap = new Hero), saved[2]);
	load(local(), saved[3]);
	world.slimes.clear();
	for (int hp : slimes) world.slimes.push_back({hp});
	world.coins = coins;
	world.score = score;
}

static int sum_slimes() {
	int n = 0;
	for (auto &s : world.slimes) n += s.hp;
	return n;
}

static void round(int tick) {
	world.hero.x++;
	heap->x += 2;
	local().x += 3;
	world.score++;
	printf("tick=%d pid=%d lives=%d,%d,%d,%d x=%d,%d,%d extra=%d size=%d slimes=%d coins=%d score=%d hooks=%d failed=%d same=%d sides=%d\n", tick,
	       (int)getpid(), world.hero.lives, constant.lives, heap->lives, local().lives, world.hero.x, heap->x, local().x, extra(world.hero),
	       (int)sizeof(Hero), sum_slimes(), (int)world.coins.size(), world.score, hooks, failed, is_constant(&constant), count_sides(*shape));
	fflush(stdout);
}

static void nested() {
	int before = world.hero.x;
	hotcraft_frame();
	if (world.hero.x != before) abort();
}

static void slow() {
	int before = world.hero.lives;
	while (there("busy")) usleep(1000);
	if (world.hero.lives != before) abort();
}

static void *busy(void *) {
	for (;;) {
		if (there("busy")) slow();
		usleep(1000);
	}
}

static void frame(int tick) {
	round(tick);
	if (there("nested")) nested();
	usleep(1000);
}

static void start() {
	heap = new Hero;
	shape = new game::Shape;
#ifdef REFUSED
	shape = new game::Odd;
#endif
	world.hero.self = &world.hero;
	world.slimes = {{10}, {20}};
	world.coins = {{1}, {2}, {3}};
}

// Newer versions of glibc guard stacks like this, with nothing in /proc/PID/maps.
static void guard(pthread_attr_t *a) {
#ifdef __linux__
	const size_t size = 1 << 20;
	char *p = (char *)mmap(0, 2 * size, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	const int guard_install = 102;
	madvise(p + size, 4096, guard_install);
	pthread_attr_setstack(a, p, size);
#endif
}

int main(int argc, char **argv) {
	if (chdir(argv[1])) return 1;
	start();
	if (argc > 2) fork();
	pthread_t t;
	pthread_attr_t a;
	pthread_attr_init(&a);
	guard(&a);
	pthread_create(&t, &a, busy, 0);
	for (int tick = 1; !there("quit"); tick++) {
		frame(tick);
		if (!there("nested")) hotcraft_frame();
	}
	return 0;
}
