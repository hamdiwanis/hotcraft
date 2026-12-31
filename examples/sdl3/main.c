#define SDL_MAIN_USE_CALLBACKS
#include <SDL3/SDL.h>
#include <SDL3/SDL_main.h>

typedef struct App {
	SDL_Window *window;
	SDL_Renderer *renderer;
	float x;
} App;

SDL_AppResult SDL_AppInit(void **state, int argc, char **argv) {
	static App app;
	*state = &app;
	if (!SDL_Init(SDL_INIT_VIDEO) || !SDL_CreateWindowAndRenderer("SDL3", 640, 360, 0, &app.window, &app.renderer)) {
		SDL_Log("%s", SDL_GetError());
		return SDL_APP_FAILURE;
	}
	SDL_SetRenderVSync(app.renderer, 1);
	return SDL_APP_CONTINUE;
}

static void move(App *app) {
	app->x += 2;
	if (app->x > 640) app->x = -80;
}

static void draw(App *app) {
	SDL_SetRenderDrawColor(app->renderer, 0x20, 0x30, 0x40, 0xff);
	SDL_RenderClear(app->renderer);
	SDL_SetRenderDrawColor(app->renderer, 0xff, 0xc0, 0x40, 0xff);
	SDL_RenderFillRect(app->renderer, &(SDL_FRect){app->x, 140, 80, 80});
}

SDL_AppResult SDL_AppIterate(void *state) {
	App *app = state;
	move(app);
	draw(app);
	SDL_RenderPresent(app->renderer);
	return SDL_APP_CONTINUE;
}

SDL_AppResult SDL_AppEvent(void *state, SDL_Event *event) {
	return event->type == SDL_EVENT_QUIT ? SDL_APP_SUCCESS : SDL_APP_CONTINUE;
}

void SDL_AppQuit(void *state, SDL_AppResult result) {
	SDL_Quit();
}
