#pragma once
#include <stdexcept>

struct Game {
	int points = 0;
	int lives = 3;
	void hurt() { lives--; }
};

struct Sound {
	virtual ~Sound() {}
	virtual int play(int volume) = 0;
};

struct Beep : Sound {
	int play(int volume) override;
};

template <class T> T doubled(T v) { return v + v; }

extern Game game;

int jump(Game &g, float height);
void relay();
int points();
int count_down(int n);
int sum(int n, ...);
int many(int a, int b, int c, int d, int e, int f, int g, double h, int i);
int throws(int x);
int catches(int x);
void drain();
int unused();

extern "C" int c_twice(int x);
