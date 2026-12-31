#include <dlfcn.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>

int main(int, char **argv) {
	int (*f)() = nullptr;
	for (int tick = 0;; tick++) {
		if (!f && !access(argv[2], F_OK)) {
			void *lib = dlopen(argv[1], RTLD_NOW);
			f = lib ? (int (*)())dlsym(lib, "f") : nullptr;
			if (!f) return 2;
		}
		printf("tick=%d pid=%d loaded=%d f=%d\n", tick, (int)getpid(), f != nullptr, f ? f() : 0);
		fflush(stdout);
		timespec t = {0, 20000000};
		nanosleep(&t, nullptr);
	}
}
