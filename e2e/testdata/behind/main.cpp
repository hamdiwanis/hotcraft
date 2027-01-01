#include "hotcraft.h"
#include <cstdio>
#include <cstring>
#include <new>
#include <pthread.h>
#include <string>
#include <unistd.h>

struct Hero {
	std::string name;
	// NEW
	int lives = 3, x = 0;
	Hero(const char *n) : name(n) {}
	~Hero() { lives = 0; }
};
HOTCRAFT_CARRIES(Hero);

static Hero hero("hero"), other("other");
static Hero *current;
static struct Holder {
	long room[8];
	Hero *kept;
} *holder;
static const char *mode;
static int lives, x, tick, hooks, failed;

static bool is(const char *m) { return !strcmp(mode, m); }

static void point() {
	if (is("global") || is("cleared")) current = &hero;
	if (is("heap") || is("cleared")) holder->kept = &hero;
}

HOTCRAFT_BEFORE_PATCH(save) {
	if (!hotcraft_changed(patch, "Hero")) return;
	lives = hero.lives;
	x = hero.x;
	if (is("cleared")) holder->kept = current = nullptr;
}

HOTCRAFT_AFTER_PATCH(load) {
	if (!hotcraft_changed(patch, "Hero")) return;
	hooks++;
	failed += patch->failed;
	if (!patch->failed) new (&hero) Hero("hero"), new (&other) Hero("other");
	hero.lives = lives;
	hero.x = x;
	point();
}

static Hero &get() { return hero; }

static void round(Hero &h) {
	h.x++;
	printf("tick=%d pid=%d x=%d lives=%d size=%d hooks=%d failed=%d name=%s\n", ++tick, (int)getpid(), hero.x, hero.lives, (int)sizeof(Hero), hooks,
	       failed, hero.name.c_str());
	fflush(stdout);
}

struct Painter {
	Hero *h;
	Painter(Hero *hero);
	~Painter();
	void draw();
};
Painter::Painter(Hero *hero) : h(hero) {}
Painter::~Painter() {}
void Painter::draw() { round(*h); }

static void called(Hero *h) {
	for (;;) {
		hotcraft_frame();
		round(*h);
		usleep(1000);
	}
}

static void in_register() {
	register Hero *h = &get();
	for (;;) {
		hotcraft_frame();
		round(*h);
		usleep(1000);
	}
}

static void in_array() {
	Hero *all[2] = {&get(), nullptr};
	for (int n = 0;; n ^= 1) {
		hotcraft_frame();
		if (all[n]) round(*all[n]);
		usleep(1000);
	}
}

static void in_static() {
	static Hero &kept = get();
	for (;;) {
		hotcraft_frame();
		round(kept);
		usleep(1000);
	}
}

static void in_object() {
	Painter p(&get());
	for (;;) {
		hotcraft_frame();
		p.draw();
		usleep(1000);
	}
}

static void *watch(void *p) {
	Hero *h = (Hero *)p;
	for (;;) {
		usleep(1000);
		if (h == nullptr) break;
	}
	return nullptr;
}

static void each_round() {
	char text[2000];
	for (;;) {
		Hero &before = get();
		round(before);
		{
			Painter p(&get());
			p.draw();
		}
		hotcraft_frame();
		Hero &later = get();
		Painter p(&later);
		p.draw();
		if (tick < 0) puts(text);
		usleep(1000);
	}
}

int main(int argc, char **argv) {
	mode = argv[1];
	holder = new Holder();
	point();
	if (is("call")) called(&get());
	if (is("register")) in_register();
	if (is("array")) in_array();
	if (is("static")) in_static();
	if (is("object")) in_object();
	if (is("each")) each_round();
	pthread_t t = 0; // or it has what an earlier call left there
	if (is("thread")) pthread_create(&t, nullptr, watch, &get());
	if (is("main")) {
		Hero &h = get();
		for (;;) {
			hotcraft_frame();
			round(h);
			usleep(1000);
		}
	}
	for (;;) {
		hotcraft_frame();
		round(get());
		usleep(1000);
	}
}
