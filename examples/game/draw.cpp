#include "shapes.h"
#include <SDL3/SDL.h>
#include <algorithm>
#include <cmath>

const unsigned sky_top = 0x3d9be9, sky_bottom = 0xdcf3ff;

// The same number for the same n, from 0 to 1.
static float chance(int n) {
	float s = std::sin(n * 127.1f + 3) * 43758.5f;
	return s - std::floor(s);
}

static void draw_sky(const Game &game) {
	box(-2, -2, view_width + 4, view_height + 4, 0, sky_top, sky_bottom);
	glow(770, 105, 210, 0xfff2b8, 0.75f);
	oval(770, 105, 40, 40, 0xfffbe0, 0xffe58a);

	unsigned white = mix(0xffffff, sky_bottom, 0.15f), shade = mix(0xd3e6f2, sky_bottom, 0.4f);
	for (int i = 0; i < 6; i++) {
		float size = 0.6f + 0.6f * chance(i), y = 60 + 120 * chance(i + 40);
		float x = std::fmod(i * 230 + 100 * chance(i + 20) + game.time * 6 + 9000 - game.camera * 0.12f, 1380) - 200;
		oval(x - 42 * size, y + 6 * size, 34 * size, 20 * size, white, shade);
		oval(x + 44 * size, y + 8 * size, 32 * size, 18 * size, white, shade);
		oval(x + 14 * size, y - 10 * size, 34 * size, 30 * size, white, shade);
		oval(x - 14 * size, y, 40 * size, 27 * size, white, shade);
	}
}

static void draw_hills(const Game &game) {
	struct Range {
		float speed, height, size, bend;
		unsigned color;
		float haze;
	};
	for (Range r : {Range{0.15f, 285, 46, 0.0042f, 0x5f9ea0, 0.62f}, Range{0.3f, 345, 38, 0.0065f, 0x5cb37c, 0.4f}, Range{0.5f, 392, 22, 0.011f, 0x4fae5f, 0.16f}}) {
		Vec edge[82];
		auto height = [&](float x) { return r.height + r.size * (std::sin(x * r.bend) + 0.45f * std::sin(x * r.bend * 2.3f + 1)); };
		for (int i = 0; i < 82; i++) edge[i] = {i * 12.0f, height(i * 12 + game.camera * r.speed)};
		unsigned near = mix(r.color, sky_bottom, r.haze);
		if (r.haze < 0.5f)
			for (int i = (int)(game.camera * r.speed / 74); i < (game.camera * r.speed + view_width) / 74 + 1; i++) {
				if (chance(i + (int)(r.height)) < 0.45f) continue;
				float at = i * 74 + 40 * chance(i), x = at - game.camera * r.speed, y = height(at) + 5, size = 0.7f + 0.6f * chance(i + 9);
				unsigned leaves = mix(near, 0x14532d, 0.35f);
				box(x - 2.5f * size, y - 14 * size, 5 * size, 16 * size, 1, mix(near, 0x4e342e, 0.6f));
				for (int k = 0; k < 3; k++) {
					float w = (19 - 4.5f * k) * size, foot = y - (9 + 13 * k) * size;
					Vec tree[] = {{x - w, foot}, {x, foot - 24 * size}, {x + w, foot}};
					fill(tree, 3, mix(leaves, 0xffffff, 0.18f), leaves);
				}
			}
		ridge(edge, 82, view_height, mix(near, 0xffffff, 0.16f), near);
	}
}

static void draw_ground(float x, float y, float width, int first_column) {
	box(x, y, width, view_height - y + 30, 12, 0xa8734a, 0x5d3a25);
	for (int i = 0; i < width / 20; i++) {
		int n = first_column * 3 + i;
		float px = x + 14 + i * 20 + 8 * chance(n), py = y + 34 + 78 * chance(n + 500), size = 2 + 5 * chance(n + 900);
		if (px < x + width - 14) oval(px, py, size * 1.4f, size, 0xc09468, 0x7b5238, 0.8f);
	}
	box(x - 3, y - 3, width + 6, 19, 8, 0x8be05a, 0x3f9b45);
	for (int i = 0; i * 15 < width - 14; i++) oval(x + 7 + i * 15, y + 14, 8, 5 + 4 * chance(first_column * 4 + i), 0x4aa84b, 0x3b9142);
	box(x, y - 2, width, 4, 2, 0xb8f28a, 0x9be86d, 0.8f);
}

static void draw_grass(float x, float y, float width, int first_column, float time) {
	for (int i = 0; i * 12 < width - 10; i++) {
		int n = first_column * 5 + i;
		if (chance(n) < 0.4f) continue;
		float at = x + 6 + i * 12, high = 6 + 8 * chance(n + 70), sway = 2.5f * std::sin(time * 2 + at * 0.03f + n);
		triangle({at - 3, y}, {at + sway - 2, y - high}, {at + 2, y}, 0x5cc24f);
		triangle({at + 1, y}, {at + sway + 5, y - high * 0.8f}, {at + 5, y}, 0x79d65f);
		if (chance(n + 300) > 0.86f) {
			oval(at + sway, y - high - 3, 4, 4, chance(n + 1) > 0.5f ? 0xff8fb1 : 0xfff176);
			oval(at + sway, y - high - 3, 1.6f, 1.6f, 0xffffff);
		}
	}
}

static void draw_bricks(float x, float y, float width) {
	box(x + 3, y + 5, width - 2, 28, 6, 0x000000, 0x000000, 0.14f);
	box(x, y, width - 2, 28, 6, 0xb5653a, 0x8a4526);
	for (int row = 0; row < 2; row++)
		for (float left = row ? -15 : 0; left < width - 6; left += 30) {
			float from = std::max(left, 0.0f) + 2, to = std::min(left + 30, width - 2) - 2;
			box(x + from, y + 2 + row * 12.5f, to - from, 10.5f, 2.5f, row ? 0xe39a63 : 0xf6b880, row ? 0xcb7a46 : 0xdf9158);
		}
}

static void draw_spikes(float x, float y, float width) {
	box(x - 4, y + 32, width + 8, view_height - y, 2, 0x6f4a31, 0x4a2d1c);
	for (float at = x; at < x + width - 1; at += 20) {
		Vec light[] = {{at + 1, y + 35}, {at + 10, y + 1}, {at + 11, y + 35}}, dark[] = {{at + 10, y + 35}, {at + 10, y + 1}, {at + 19, y + 35}};
		fill(dark, 3, 0xa3b4bf, 0x55656f);
		fill(light, 3, 0xffffff, 0x9fb0bb);
	}
}

static void draw_flag(float x, float y, float time) {
	oval(x + 30, y + 58, 16, 4, 0x000000, 0x000000, 0.2f);
	box(x + 27, y - 62, 6, 122, 3, 0xf5f5f5, 0x90a4ae);
	oval(x + 30, y - 64, 6, 6, 0xffe082, 0xf5a800);
	for (int i = 0; i < 14; i++) {
		auto wave = [&](int k) { return 3.5f * std::sin(time * 6 - k * 0.55f) * k / 14; };
		float left = x + 33 + i * 4, top = y - 56 + i * 1.4f, bottom = y - 20 - i * 1.4f;
		Vec part[] = {{left, top + wave(i)}, {left + 5, top + 1.4f + wave(i + 1)}, {left + 5, bottom - 1.4f + wave(i + 1)}, {left, bottom + wave(i)}};
		fill(part, 4, mix(0xff5a5a, 0xb71c1c, 0.5f + 0.5f * std::sin(time * 6 - i * 0.55f)), 0xc62828);
	}
}

static void draw_level(const Game &game) {
	int first = (int)(game.camera / tile) - 1, last = first + 19;
	for (int row = 0; row < 8; row++)
		for (int from = first, to; from < last; from = to) {
			auto kind = [&](int column) { return tile_at((std::clamp(column, 0, level_width() - 1) + 0.5f) * tile, row * tile + 1); };
			for (to = from + 1; to < last && kind(to) == kind(from); to++) {}
			float x = from * tile - game.camera, y = row * tile, width = (to - from) * tile;
			switch (kind(from)) {
			case '#':
				draw_grass(x, y, width, from, game.time);
				draw_ground(x, y, width, from);
				break;
			case ' ':
				if (row == 7) box(x - 1, y + 4, width + 2, view_height - y, 0, mix(0x4fae5f, sky_bottom, 0.16f), 0x0d2530); // a pit
				break;
			case '=': draw_bricks(x, y, width); break;
			case '^': draw_spikes(x, y, width); break;
			case 'F': draw_flag(x, y, game.time); break;
			}
		}
}

static void draw_coin(const Coin &coin, const Game &game) {
	if (coin.taken) return;
	float x = coin.at.x - game.camera, y = coin.at.y + 3 * std::sin(game.time * 3 + coin.at.x), face = std::fabs(std::cos(game.time * 2.5f + coin.at.x));
	glow(x, y, 30, 0xffe57f, 0.35f);
	oval(x, y, 3 + 12 * face, 15, 0xffc928, 0xd98200);
	oval(x, y, 1 + 9.5f * face, 12, 0xfff0a0, 0xffbe1a);
	oval(x, y, 0.5f + 6.5f * face, 8.5f, 0xf2a80c, 0xffd650);
	if (face > 0.5f) line({x - 5 * face, y - 3}, {x - 2 * face, y - 8}, 2.2f, 0xffffff);
}

static void draw_eyes(float x, float y, float apart, float size, float look, bool shut) {
	for (float side : {-apart, apart}) {
		if (shut) {
			line({x + side - size * 0.7f, y}, {x + side + size * 0.7f, y}, 2, 0x2b2b3a);
			continue;
		}
		oval(x + side, y, size, size * 1.2f, 0xffffff, 0xe3ecf5);
		oval(x + side + look, y + 0.8f, size * 0.52f, size * 0.68f, 0x2b2b3a);
		oval(x + side + look - 0.8f, y - 1, size * 0.2f, size * 0.24f, 0xffffff);
	}
}

static void draw_slime(const Slime &slime, const Game &game) {
	float x = slime.at.x - game.camera, y = slime.at.y + 30;
	if (slime.squashed) {
		oval(x, y - 3, 30, 5, 0xb06be0, 0x7a35b5);
		return;
	}
	float wobble = 2.4f * std::sin(game.time * 7 + slime.at.y), w = 25 + wobble, h = 37 - 1.6f * wobble;
	oval(x, y, w + 3, 4, 0x000000, 0x000000, 0.2f);
	Vec body[26];
	for (int i = 0; i < 26; i++) {
		float angle = 3.1415927f * (1 + i / 25.0f), wide = 1 + 0.12f * std::pow(1 + std::sin(angle), 2);
		body[i] = {x + w * wide * std::cos(angle), y + h * std::sin(angle)};
	}
	fill(body, 26, 0xc88bf5, 0x7a35b5);
	oval(x - 8, y - h * 0.82f, 7, 3.5f, 0xffffff, 0xe6c8ff, 0.7f);
	float look = slime.speed > 0 ? 2 : -2;
	draw_eyes(x + 2 * look, y - h * 0.5f, 8, 5.5f, look, std::fmod(game.time + slime.at.y * 0.1f, 2.7f) < 0.12f);
	line({x + 2 * look - 4, y - h * 0.2f}, {x + 2 * look + 4, y - h * 0.2f}, 2.4f, 0x4a1d73);
}

static void draw_hero(const Hero &hero, const Game &game) {
	float x = hero.at.x - game.camera, y = hero.at.y, side = hero.facing;
	bool runs = hero.grounded && hero.speed.x != 0;
	float stride = runs ? std::sin(game.time * 17) : hero.grounded ? 0 : 0.7f;
	float stretch = std::clamp(std::fabs(hero.speed.y) / 6000, 0.0f, 0.13f), bob = runs ? 1.5f * std::fabs(std::cos(game.time * 17)) : 0;

	if (hero.grounded) oval(x, y + 24, 19, 4, 0x000000, 0x000000, 0.22f);
	for (float leg : {-1.0f, 1.0f}) { // feet
		float fx = x + 7 * leg + 7 * stride * leg * side, fy = y + 20 - 5 * std::fmax(0, stride * leg);
		line({x + 6 * leg, y + 10}, {fx, fy - 3}, 7, 0x2f4058);
		box(fx - 7 + 2 * side, fy - 3, 14, 7, 3.5f, 0x51678a, 0x263449);
	}
	y -= bob;
	Vec knot = {x - 13 * side, y + 3};
	for (int i = 0; i < 6; i++) { // scarf
		float t = game.time * 11 - i * 0.8f, away = hero.speed.x != 0 ? 6.5f : 2.5f;
		Vec next = {knot.x - away * side, knot.y + 1.6f * std::sin(t) + (hero.speed.x != 0 ? 0.3f : 3) - hero.speed.y * 0.002f};
		line(knot, next, 7.5f - 0.6f * i, i % 2 ? 0x1fa395 : 0x2ec4b6);
		knot = next;
	}
	oval(x, y - 3, 19 * (1 - stretch), 21 * (1 + stretch), 0xff8a65, 0xd32f2f);
	oval(x - 6 * side, y - 15, 6, 3.5f, 0xffffff, 0xffc4b0, 0.55f);
	box(x - 16, y + 1, 32, 7, 3.5f, 0x3ad6c7, 0x1fa395);
	oval(x + 5 * side, y - 7, 12.5f, 9, 0xffedd6, 0xffd2a6);
	draw_eyes(x + 6 * side, y - 8, 4.6f, 3.6f, 1.2f * side, std::fmod(game.time, 3.1f) < 0.12f);
}

static void draw_score(const Game &game) {
	box(18, 16, 252, 36, 18, 0x10243a, 0x10243a, 0.42f);
	oval(40, 34, 10, 10, 0xffc928, 0xd98200);
	oval(40, 34, 7, 7, 0xfff0a0, 0xffbe1a);
	number(60, 25, game.score, 0xffffff);
	for (float leaf : {-4.0f, 4.0f}) oval(128 + leaf, 31, 5.5f, 5.5f, 0xff6b6b); // a heart: how often it broke
	triangle({119, 33}, {128, 44}, {137, 33}, 0xff6b6b);
	number(148, 25, game.falls, 0xffffff);
	line({206, 24}, {206, 45}, 3, 0xffffff);
	triangle({207, 23}, {221, 29}, {207, 35}, 0xff5a5a);
	number(232, 25, game.laps + 1, 0xffffff);
}

void draw(SDL_Renderer *renderer, const Game &game) {
	draw_to(renderer);
	draw_sky(game);
	draw_hills(game);
	draw_level(game);
	for (const Coin &coin : game.coins) draw_coin(coin, game);
	for (const Slime &slime : game.slimes) draw_slime(slime, game);
	draw_hero(game.hero, game);
	draw_score(game);
	SDL_RenderPresent(renderer);
}
