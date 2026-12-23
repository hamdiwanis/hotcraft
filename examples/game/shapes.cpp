#include "shapes.h"
#include <SDL3/SDL.h>
#include <algorithm>
#include <cmath>
#include <string>

static SDL_Renderer *out;
static const float turn = 6.2831853f;

void draw_to(SDL_Renderer *renderer) {
	out = renderer;
	SDL_SetRenderDrawBlendMode(out, SDL_BLENDMODE_BLEND);
}

static SDL_FColor color(unsigned rgb, float alpha) {
	return {(rgb >> 16 & 255) / 255.0f, (rgb >> 8 & 255) / 255.0f, (rgb & 255) / 255.0f, alpha};
}

unsigned mix(unsigned a, unsigned b, float part) {
	unsigned result = 0;
	for (int shift : {16, 8, 0}) {
		float x = a >> shift & 255, y = b >> shift & 255;
		result |= (unsigned)(x + (y - x) * part) << shift;
	}
	return result;
}

// The edge is smooth because the outermost pixel fades out.
void fill(const Vec *corners, int count, unsigned top, unsigned bottom, float alpha) {
	float low = corners[0].y, high = low, area = 0;
	Vec middle = {0, 0};
	for (int i = 0; i < count; i++) {
		Vec a = corners[i], b = corners[(i + 1) % count];
		low = std::min(low, a.y), high = std::max(high, a.y);
		area += a.x * b.y - b.x * a.y;
		middle.x += a.x / count, middle.y += a.y / count;
	}
	auto shade = [&](float y, float a) { return color(mix(top, bottom, std::clamp((y - low) / (high - low + 0.01f), 0.0f, 1.0f)), a); };

	std::vector<SDL_Vertex> points = {{{middle.x, middle.y}, shade(middle.y, alpha), {0, 0}}};
	std::vector<int> order;
	for (int i = 0; i < count; i++) {
		Vec before = corners[(i + count - 1) % count], at = corners[i], after = corners[(i + 1) % count];
		Vec out = {after.y - before.y, before.x - after.x};
		float length = std::hypot(out.x, out.y) * (area > 0 ? 1 : -1) + 0.0001f;
		out = {out.x / length * 0.6f, out.y / length * 0.6f};
		points.push_back({{at.x - out.x, at.y - out.y}, shade(at.y, alpha), {0, 0}});
		points.push_back({{at.x + out.x, at.y + out.y}, shade(at.y, 0), {0, 0}});
		int here = 1 + 2 * i, next = 1 + 2 * ((i + 1) % count);
		order.insert(order.end(), {0, here, next, here, here + 1, next, next, here + 1, next + 1});
	}
	SDL_RenderGeometry(::out, nullptr, points.data(), (int)points.size(), order.data(), (int)order.size());
}

void ridge(const Vec *edge, int count, float floor, unsigned top, unsigned bottom) {
	std::vector<SDL_Vertex> points;
	std::vector<int> order;
	for (int i = 0; i < count; i++) {
		points.push_back({{edge[i].x, edge[i].y - 0.6f}, color(top, 0), {0, 0}});
		points.push_back({{edge[i].x, edge[i].y + 0.6f}, color(top, 1), {0, 0}});
		points.push_back({{edge[i].x, floor}, color(bottom, 1), {0, 0}});
		if (i == 0) continue;
		int a = 3 * i;
		order.insert(order.end(), {a - 3, a, a - 2, a, a + 1, a - 2, a - 2, a + 1, a - 1, a + 1, a + 2, a - 1});
	}
	SDL_RenderGeometry(out, nullptr, points.data(), (int)points.size(), order.data(), (int)order.size());
}

void oval(float x, float y, float rx, float ry, unsigned top, unsigned bottom, float alpha) {
	const int count = 32;
	Vec corners[count];
	for (int i = 0; i < count; i++) corners[i] = {x + rx * std::cos(turn * i / count), y + ry * std::sin(turn * i / count)};
	fill(corners, count, top, bottom, alpha);
}

void oval(float x, float y, float rx, float ry, unsigned color) { oval(x, y, rx, ry, color, color); }

void box(float x, float y, float w, float h, float round, unsigned top, unsigned bottom, float alpha) {
	const int steps = 5;
	Vec corners[4 * (steps + 1)];
	int n = 0;
	round = std::clamp(round, 0.1f, std::min(w, h) / 2 - 0.1f);
	for (int corner = 0; corner < 4; corner++) {
		float cx = corner == 0 || corner == 3 ? x + w - round : x + round;
		float cy = corner < 2 ? y + h - round : y + round;
		for (int i = 0; i <= steps; i++) {
			float angle = turn / 4 * (corner + (float)i / steps);
			corners[n++] = {cx + round * std::cos(angle), cy + round * std::sin(angle)};
		}
	}
	fill(corners, n, top, bottom, alpha);
}

void box(float x, float y, float w, float h, float round, unsigned color) { box(x, y, w, h, round, color, color); }

void triangle(Vec a, Vec b, Vec c, unsigned color) {
	Vec corners[] = {a, b, c};
	fill(corners, 3, color, color);
}

void line(Vec a, Vec b, float width, unsigned color) {
	const int half = 6;
	Vec corners[2 * half + 2];
	float along = std::atan2(b.y - a.y, b.x - a.x);
	for (int i = 0; i <= half; i++) {
		float angle = along + turn / 4 + turn / 2 * i / half;
		corners[i] = {a.x + width / 2 * std::cos(angle), a.y + width / 2 * std::sin(angle)};
		corners[half + 1 + i] = {b.x - width / 2 * std::cos(angle), b.y - width / 2 * std::sin(angle)};
	}
	fill(corners, 2 * half + 2, color, color);
}

void glow(float x, float y, float radius, unsigned rgb, float alpha) {
	const int count = 40;
	std::vector<SDL_Vertex> points = {{{x, y}, color(rgb, alpha), {0, 0}}};
	std::vector<int> order;
	for (int i = 0; i < count; i++) {
		points.push_back({{x + radius * std::cos(turn * i / count), y + radius * std::sin(turn * i / count)}, color(rgb, 0), {0, 0}});
		order.insert(order.end(), {0, 1 + i, 1 + (i + 1) % count});
	}
	SDL_RenderGeometry(out, nullptr, points.data(), (int)points.size(), order.data(), (int)order.size());
}

// Each digit is one stroke through a grid of 3 by 5 points, numbered like
// this: 0 1 2 in the first row, 3 4 5 in the second, and so on.
void number(float x, float y, int n, unsigned color) {
	static const std::vector<int> strokes[10] = {
		{1, 3, 9, 13, 11, 5, 1}, {3, 1, 13}, {3, 1, 5, 12, 14}, {0, 2, 7, 11, 13, 9}, {10, 1, 9, 11},
		{2, 0, 6, 7, 11, 13, 12}, {2, 1, 6, 9, 13, 11, 7, 6}, {0, 2, 13}, {7, 3, 1, 5, 7, 9, 13, 11, 7}, {8, 7, 3, 1, 5, 8, 13},
	};
	for (char c : std::to_string(n)) {
		const std::vector<int> &stroke = strokes[c - '0'];
		for (size_t i = 1; i < stroke.size(); i++) {
			auto at = [&](int p) { return Vec{x + p % 3 * 5, y + p / 3 * 4.5f}; };
			line(at(stroke[i - 1]), at(stroke[i]), 3.4f, color);
		}
		x += 17;
	}
}
