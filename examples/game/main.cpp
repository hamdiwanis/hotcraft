// A small platformer, to edit while it runs. See README.md for ideas.
#include "game.h"
#include <SDL3/SDL.h>
#include <SDL3/SDL_main.h>
#include <cstring>

static bool playing = true;
static bool automatic = false; // the game plays itself

static Input read_input() {
	const bool *keys = SDL_GetKeyboardState(nullptr);
	return {keys[SDL_SCANCODE_LEFT] || keys[SDL_SCANCODE_A], keys[SDL_SCANCODE_RIGHT] || keys[SDL_SCANCODE_D],
	        keys[SDL_SCANCODE_SPACE] || keys[SDL_SCANCODE_UP] || keys[SDL_SCANCODE_W]};
}

static void handle_events() {
	SDL_Event event;
	while (SDL_PollEvent(&event)) {
		if (event.type == SDL_EVENT_QUIT) playing = false;
		if (event.type != SDL_EVENT_KEY_DOWN || event.key.repeat) continue;
		if (event.key.key == SDLK_ESCAPE) playing = false;
		if (event.key.key == SDLK_TAB) automatic = !automatic;
	}
}

// The loop in main never ends, so it keeps its old code. What a frame does is
// in a function of its own, which gets new code like any other.
static void frame(SDL_Renderer *renderer, Game &game, float seconds) {
	const float dt = 1 / 120.0f;
	static float left = 0;
	handle_events();
	for (left += SDL_min(seconds, 0.1f); left >= dt; left -= dt) update(game, automatic ? autopilot(game) : read_input(), dt);
	draw(renderer, game);
}

int main(int argc, char **argv) {
	for (int i = 1; i < argc; i++) automatic |= !strcmp(argv[i], "--auto");
	SDL_Window *window;
	SDL_Renderer *renderer;
	if (!SDL_Init(SDL_INIT_VIDEO) || !SDL_CreateWindowAndRenderer("hotcraft demo", view_width, view_height, SDL_WINDOW_RESIZABLE | SDL_WINDOW_HIGH_PIXEL_DENSITY, &window, &renderer)) {
		SDL_Log("%s", SDL_GetError());
		return 1;
	}
	SDL_SetRenderLogicalPresentation(renderer, view_width, view_height, SDL_LOGICAL_PRESENTATION_LETTERBOX);
	SDL_SetRenderVSync(renderer, 1);

	Game game = {};
	enter_level(game);
	for (Uint64 last = SDL_GetTicksNS(); playing;) {
		Uint64 now = SDL_GetTicksNS();
		frame(renderer, game, (now - last) / 1e9f);
		last = now;
	}
	SDL_Quit();
}
