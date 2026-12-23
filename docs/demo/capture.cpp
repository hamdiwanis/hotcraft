// Added to the game for the recording: sends its frames to ffmpeg.
#include <SDL3/SDL.h>
#include <cstdio>
#include <cstdlib>

void capture(SDL_Renderer *renderer) {
	static const int fps = atoi(getenv("CAPTURE_FPS"));
	static FILE *out = nullptr;
	static Uint64 start = SDL_GetTicksNS();
	static Uint64 frames = 0;
	if (SDL_GetTicksNS() - start < frames * SDL_NS_PER_SECOND / fps) {
		SDL_Delay(2);
		return;
	}
	SDL_Surface *raw = SDL_RenderReadPixels(renderer, nullptr);
	SDL_Surface *s = SDL_ConvertSurface(raw, SDL_PIXELFORMAT_BGRA32);
	if (!out) {
		char command[500];
		snprintf(command, sizeof command, "ffmpeg -loglevel error -y -f rawvideo -pix_fmt bgra -s %dx%d -r %d -i - -c:v ffv1 '%s'", s->w, s->h, fps, getenv("CAPTURE_TO"));
		out = popen(command, "w");
		printf("first frame\n");
		fflush(stdout);
	}
	// A slow frame is shown for longer, so that the recording keeps the time.
	for (; frames * SDL_NS_PER_SECOND / fps <= SDL_GetTicksNS() - start; frames++) {
		for (int y = 0; y < s->h; y++) fwrite((char *)s->pixels + y * s->pitch, 4, s->w, out);
		if (frames == (Uint64)fps * atoi(getenv("CAPTURE_SECONDS")) - 1) {
			pclose(out);
			exit(0);
		}
	}
	SDL_DestroySurface(s);
	SDL_DestroySurface(raw);
}
