#pragma once
#include <vector>

namespace game {

struct Hero {
	int lives = 3;
	// NEW
	int x = 1;
	Hero *self = nullptr;
};

struct Slime {
	int hp;
};

struct Coin {
	int worth;
};

struct Game {
	Hero hero;
	std::vector<Slime> slimes;
	std::vector<Coin> coins;
	int score = 0;
	~Game();
};

struct Shape {
	virtual ~Shape() {}
	virtual int sides() { return 4; }
};

#ifdef REFUSED
struct Odd : Shape {
	int sides() override { return 3; }
};
#endif

} // namespace game

int extra(const game::Hero &hero);
int count_sides(game::Shape &shape);
bool is_constant(const game::Hero *hero);
