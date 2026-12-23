#include "game.h"
#include <algorithm>
#include <cmath>

const float gravity = 2000;
const float run_speed = 260;
const float jump_speed = 780;

static bool solid(float x, float y) {
	char t = tile_at(x, y);
	return t == '#' || t == '=' || t == '^';
}

static bool near(Vec a, Vec b, float distance) { return std::hypot(a.x - b.x, a.y - b.y) < distance; }

// The hero is 36 pixels wide and 48 high; `at` is the middle.
static void move_hero(Hero &hero, float dt) {
	float x = hero.at.x + hero.speed.x * dt;
	float side = x + (hero.speed.x > 0 ? 18 : -18);
	if (solid(side, hero.at.y - 20) || solid(side, hero.at.y + 20)) x = hero.at.x;
	hero.at.x = x;

	float y = hero.at.y + hero.speed.y * dt;
	float end = y + (hero.speed.y > 0 ? 24 : -24);
	hero.grounded = false;
	if (solid(x - 14, end) || solid(x + 14, end)) {
		if (hero.speed.y > 0) {
			hero.grounded = true;
			y = std::floor(end / tile) * tile - 24.01f;
		} else {
			y = hero.at.y;
		}
		hero.speed.y = 0;
	}
	hero.at.y = y;
}

static void move_slime(Slime &slime, float dt) {
	float x = slime.at.x + slime.speed * dt;
	float side = x + (slime.speed > 0 ? 22 : -22);
	if (solid(side, slime.at.y) || !solid(side, slime.at.y + tile)) {
		slime.speed = -slime.speed;
		return;
	}
	slime.at.x = x;
}

static void fall(Game &game) {
	game.falls++;
	game.hero = {{std::max(90.0f, game.hero.at.x - 5 * tile), 60}, {0, 0}, false, 1};
}

void update(Game &game, const Input &input, float dt) {
	Hero &hero = game.hero;
	game.time += dt;

	hero.speed.x = (input.right - input.left) * run_speed;
	if (hero.speed.x != 0) hero.facing = hero.speed.x > 0 ? 1 : -1;
	if (input.jump && hero.grounded) hero.speed.y = -jump_speed;
	hero.speed.y += gravity * dt;
	move_hero(hero, dt);

	for (Slime &slime : game.slimes) {
		if (slime.squashed) continue;
		move_slime(slime, dt);
		if (!near(hero.at, slime.at, 42)) continue;
		if (hero.speed.y > 100) {
			slime.squashed = true;
			hero.speed.y = -jump_speed * 0.6f;
			game.score += 5;
		} else {
			fall(game);
		}
	}
	for (Coin &coin : game.coins)
		if (!coin.taken && near(hero.at, coin.at, 40)) {
			coin.taken = true;
			game.score++;
		}

	if (hero.at.y > view_height + 100 || tile_at(hero.at.x, hero.at.y + 26) == '^') fall(game);
	if (tile_at(hero.at.x, hero.at.y) == 'F') {
		game.laps++;
		enter_level(game);
	}

	float target = std::clamp(hero.at.x - view_width * 0.4f, 0.0f, level_width() * tile - view_width);
	game.camera += (target - game.camera) * std::min(1.0f, 6 * dt);
}

// The game goes well if the hero runs on from here, for a bit over a second.
static bool goes_well(Game game, bool jump) {
	int falls = game.falls, laps = game.laps;
	float x = game.hero.at.x;
	for (int i = 0; i < 150; i++) {
		update(game, {false, true, jump && i == 0}, 1 / 120.0f);
		if (game.falls > falls) return false;
		if (game.laps > laps) return true;
	}
	return game.hero.at.x > x + 60;
}

// autopilot runs to the right and jumps where it has to. It tries that out
// with update, so it copes with new rules.
Input autopilot(const Game &game) {
	return {false, true, game.hero.grounded && !goes_well(game, false) && goes_well(game, true)};
}
