#pragma once
#include "hotcraft.h"
#include <cstdio>
#include <new>

struct Hero {
	int lives = 3;
	int x = 0;
	// NEW
	~Hero() { std::puts("destroyed"); }
	virtual int power() { return 5; }
};

HOTCRAFT_CARRIES(Hero);

static Hero hero;
static int lives, x, hooks;

HOTCRAFT_BEFORE_PATCH(hero) {
	if (!hotcraft_changed(patch, "Hero")) return;
	lives = hero.lives;
	x = hero.x;
}

HOTCRAFT_AFTER_PATCH(hero) {
	hooks++;
	if (!hotcraft_changed(patch, "Hero")) return;
	Hero *h = new (&hero) Hero;
	h->lives = lives;
	h->x = x;
}

static int power(Hero *h) { return h->power(); }

static const char *state() {
	static char s[80];
	hero.x++;
	std::snprintf(s, sizeof s, "%d,%d,%d,%zu,%d", hero.lives, hero.x, hooks, sizeof hero, power(&hero));
	return s;
}

inline int pace() { return 1; }

const char *engine_state();
const char *tools_state();
int engine_pace();
void engine_frame();
