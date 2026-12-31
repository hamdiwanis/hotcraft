#include <dlfcn.h>
#include <stdio.h>
#include <time.h>
#include <unistd.h>

int main(int, char **argv) {
	void *lib = dlopen(argv[1], RTLD_NOW);
	int (*f)() = lib ? (int (*)())dlsym(lib, "f") : nullptr;
	if (!f) return 2;
	for (int tick = 0;; tick++) {
		printf("tick=%d pid=%d f=%d\n", tick, (int)getpid(), f());
		fflush(stdout);
		timespec t = {0, 20000000};
		nanosleep(&t, nullptr);
	}
}
