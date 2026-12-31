#pragma once

struct Hero {
	int lives = 3;
	// NEW
	int x = 7;
	int member() { return x; }
	int kept() { return x; }
};

inline int in_header(Hero *h) { return h->x; }

int other(int n);
