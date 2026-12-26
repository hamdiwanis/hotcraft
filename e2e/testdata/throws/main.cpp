#include "step.h"
#include <chrono>
#include <cstdio>
#include <dlfcn.h>
#include <unistd.h>

int app_throws(Step *) { throw Error{1}; }

int app_passes(Step *s) {
	Tidy t{s->tidied, 1};
	return s->next->go(s->next);
}

int app_catches(Step *s) {
	try {
		return s->next->go(s->next);
	} catch (const Error &e) {
		return e.code + 0;
	}
}

static const char *dir;

static bool exists(const char *name) {
	char path[4096];
	snprintf(path, sizeof path, "%s/%s", dir, name);
	return access(path, F_OK) == 0;
}

typedef int Go(Step *);

int main(int, char **argv) {
	dir = argv[1];
	setvbuf(stdout, nullptr, _IOLBF, 0);
	Go *throws[3] = {app_throws, engine_throws}, *passes[3] = {app_passes, engine_passes}, *catches[3] = {app_catches, engine_catches};
	int n = 2;
	const char *name = "main", *load = "load";
	bool forked = false;
	while (!exists("stop")) {
		if (!forked && exists("fork")) {
			forked = true;
			if (fork() == 0) name = "child", load = "load-child";
		}
		if (n == 2 && exists(load)) {
			void *h = dlopen("libplug.so", RTLD_NOW | RTLD_LOCAL);
			if (!h) return printf("dlopen: %s\n", dlerror()), 1;
			throws[2] = (Go *)dlsym(h, "plug_throws"), passes[2] = (Go *)dlsym(h, "plug_passes"), catches[2] = (Go *)dlsym(h, "plug_catches");
			n = 3;
		}
		int caught = 0, tidied = 0;
		for (int i = 0; i < n * n * n; i++) {
			Step last{throws[i % n], nullptr, nullptr}, middle{passes[i / n % n], &last, &tidied}, first{catches[i / n / n], &middle, nullptr};
			caught += first.go(&first);
		}
		auto t = std::chrono::duration_cast<std::chrono::milliseconds>(std::chrono::system_clock::now().time_since_epoch()).count();
		printf("name=%s t=%lld pid=%d modules=%d caught=%d tidied=%d\n", name, (long long)t, getpid(), n, caught, tidied);
		usleep(20000);
	}
}
