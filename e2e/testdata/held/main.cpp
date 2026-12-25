#include "hero.h"
#include "hotcraft.h"
#include <cstdio>
#include <functional>
#include <pthread.h>
#include <unistd.h>

HOTCRAFT_CARRIES(Hero);

static Hero *hero;
static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
static int started, threads = 7;

HOTCRAFT_BEFORE_PATCH(hero) {
	pthread_mutex_lock(&lock);
	delete hero;
	hero = nullptr;
}

HOTCRAFT_AFTER_PATCH(hero) {
	hero = new Hero;
	pthread_mutex_unlock(&lock);
}

struct Shape {
	virtual ~Shape() {}
	virtual int see(Hero &) { return 7; }
};
struct Spy : Shape {
	int see(Hero &h) override { return h.x; }
};

int plain(Hero *h) { return h->x; }
int plain2(Hero *h) { return h->x; }
static int hidden(void *user) { return ((Hero *)user)->x; }
static int hidden2(void *user) { return ((Hero *)user)->x; }
template <int N> int times(Hero &h) { return h.x * N; }
int by_ref(Hero &h) { return h.x; }
int by_ref2(Hero &h) { return h.x; }
int called(Hero &h) { return h.x; }

static void look() {
	pthread_mutex_lock(&lock);
	threads = hero->x;
	pthread_mutex_unlock(&lock);
}
static void *worker(void *) { for (;;) look(), usleep(1000); }
static void *idle(void *) { return nullptr; }

static int (*a)(Hero *), (*b)(Hero *), (*c)(void *), (*d)(Hero &);
static int (Hero::*e)();
static std::function<int(Hero &)> f;
static Shape *shape;

static void start() {
	hero = new Hero;
	a = plain;
	b = in_header;
	c = hidden;
	d = times<1>;
	e = &Hero::member;
	f = by_ref;
	shape = new Spy;
}

static void thread() {
	pthread_t t;
	if (!started && access("thread", F_OK) == 0) started = 1, pthread_create(&t, 0, worker, 0);
}

static int call() { return called(*hero); }

static void round(int tick) {
	printf("tick=%d plain=%d header=%d static=%d template=%d member=%d function=%d virtual=%d thread=%d called=%d other=%d size=%d\n", tick, a(hero),
	       b(hero), c(hero), d(*hero), (hero->*e)(), f(*hero), shape->see(*hero), threads, call(), other(1), (int)sizeof(Hero));
	fflush(stdout);
}

int main(int, char **argv) {
	if (chdir(argv[1])) return 1;
	start();
	for (int tick = 1;; tick++) {
		thread();
		round(tick);
		usleep(5000);
		hotcraft_frame();
	}
}
