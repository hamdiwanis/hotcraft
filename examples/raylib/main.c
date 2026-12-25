#include "raylib.h"

static Vector2 ball = {320, 180}, speed = {4, 3};

static void frame(void) {
	ball.x += speed.x;
	ball.y += speed.y;
	if (ball.x < 20 || ball.x > 620) speed.x = -speed.x;
	if (ball.y < 20 || ball.y > 340) speed.y = -speed.y;

	BeginDrawing();
	ClearBackground(GetColor(0x203040ff));
	DrawCircleV(ball, 20, ORANGE);
	EndDrawing();
}

int main(void) {
	InitWindow(640, 360, "raylib");
	SetTargetFPS(60);
	while (!WindowShouldClose()) frame();
	CloseWindow();
}
