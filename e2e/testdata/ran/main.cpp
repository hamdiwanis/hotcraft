#include "game.h"
#include <atomic>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <functional>
#include <thread>
#include <unistd.h>

static int slept = 0;
static std::atomic<int> pressed{0};
static std::atomic<long> idled{0};

static int nap() {
	usleep(1000);
	return 1;
}

static void idle() {
	for (;;) idled += nap();
}

static void on_button(int) { pressed++; }

static void frame() { slept += nap(); }

static long button(Sound &sound) {
	std::function<int(int)> callback = [](int x) { return x + 1; };
	long r = jump(game, 2.0f);
	relay();
	r = r * 10 + points() % 10;
	r = r * 10 + count_down(6);
	r = r * 10 + sum(2, 1.5, 2.5);
	r = r * 10 + many(1, 1, 1, 1, 1, 1, 1, -2.0, 1) % 10;
	r = r * 10 + catches(7);
	r = r * 10 + callback(1);
	r = r * 10 + sound.play(2);
	r = r * 10 + doubled(3);
	r = r * 10 + c_twice(4);
	drain();
	return r;
}

int main() {
	struct sigaction sa {};
	sa.sa_handler = on_button;
	sigfillset(&sa.sa_mask);
	sigaction(SIGUSR1, &sa, nullptr);
	for (int i = 0; i < 3; i++) std::thread(idle).detach();
	Sound *sound = new Beep;
	int seen = 0;
	long result = 0;
	for (int tick = 1;; tick++) {
		frame();
		for (; seen < pressed; seen++) result = button(*sound);
		printf("tick=%d pid=%d pressed=%d result=%ld points=%d lives=%d\n", tick, (int)getpid(), seen, result, game.points, game.lives);
		fflush(stdout);
	}
}
