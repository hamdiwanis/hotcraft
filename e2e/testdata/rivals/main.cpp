#include <cstdio>
#include <cstring>
#include <dlfcn.h>
#include <string>
#include <unistd.h>

int first();

static int answer() { return 1; }

int main(int, char **argv) {
	std::string dir = argv[1];
	auto open = [&](const std::string &name, int mode) {
		void *h = dlopen((dir + "/" + name).c_str(), RTLD_NOW | mode);
		if (!h) printf("dlopen: %s\n", dlerror());
		return h;
	};
	void *one = nullptr, *two = nullptr;
	int (*get_one)() = nullptr, (*get_two)() = nullptr;
	for (int tick = 1;; tick++) {
		if (!one && !access((dir + "/load").c_str(), F_OK)) {
			one = open(argv[2], strcmp(argv[4], "global") ? RTLD_LOCAL : RTLD_GLOBAL);
			two = open(argv[3], RTLD_LOCAL);
			if (!one || !two) return 1;
			get_one = (int (*)())dlsym(one, "get_one");
			get_two = (int (*)())dlsym(two, "get_two");
		}
		printf("tick=%d pid=%d first=%d main=%d", tick, (int)getpid(), first(), answer());
		if (two) printf(" one=%d two=%d", get_one(), get_two());
		printf("\n");
		fflush(stdout);
		usleep(5000);
	}
}
