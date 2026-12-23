#pragma once
#include <vector>

struct Vec {
	float x, y;
};

struct Hero {
	Vec at, speed;
	bool grounded;
	int facing; // -1 or 1
};

struct Slime {
	Vec at;
	float speed;
	bool squashed;
};

struct Coin {
	Vec at;
	bool taken;
};

struct Game {
	Hero hero;
	std::vector<Slime> slimes;
	std::vector<Coin> coins;
	int score, falls, laps;
	float time, camera;
};

struct Input {
	bool left, right, jump;
};

// A tile is 60 pixels wide and high. The window shows 16 by 9 of them.
const float tile = 60;
const int view_width = 960, view_height = 540;

// level.cpp
char tile_at(float x, float y); // in pixels
int level_width();              // in tiles
void enter_level(Game &game);

// rules.cpp
void update(Game &game, const Input &input, float dt);
Input autopilot(const Game &game);

// draw.cpp
struct SDL_Renderer;
void draw(SDL_Renderer *renderer, const Game &game);
