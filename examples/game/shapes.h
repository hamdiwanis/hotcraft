#pragma once
#include "game.h"

// Shapes with smooth edges. Colours are 0xRRGGBB, and run from the first at
// the top to the second at the bottom.

struct SDL_Renderer;
void draw_to(SDL_Renderer *renderer);

unsigned mix(unsigned a, unsigned b, float part_of_b);

void fill(const Vec *corners, int count, unsigned top, unsigned bottom, float alpha = 1); // no dents
void ridge(const Vec *edge, int count, float floor, unsigned top, unsigned bottom);       // from left to right
void oval(float x, float y, float rx, float ry, unsigned top, unsigned bottom, float alpha = 1);
void oval(float x, float y, float rx, float ry, unsigned color);
void box(float x, float y, float w, float h, float round, unsigned top, unsigned bottom, float alpha = 1);
void box(float x, float y, float w, float h, float round, unsigned color);
void triangle(Vec a, Vec b, Vec c, unsigned color);
void line(Vec a, Vec b, float width, unsigned color);
void glow(float x, float y, float radius, unsigned color, float alpha);
void number(float x, float y, int n, unsigned color);
