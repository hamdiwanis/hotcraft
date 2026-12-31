#include "shared.h"
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <dlfcn.h>
#include <unistd.h>

#ifdef __APPLE__
#define FILE_OF(name) "@rpath/lib" name ".dylib"
#else
#define FILE_OF(name) "lib" name ".so"
#endif

static const char *dir;

static bool exists(const char *name) {
	char path[4096];
	snprintf(path, sizeof path, "%s/%s", dir, name);
	return access(path, F_OK) == 0;
}

const void *app_where() { return nullptr; }

int kind() {
	Base *b = engine_make();
	return b ? 1 : 0;
}

int caught() {
	try {
		engine_fail();
	} catch (...) {
		return -1;
	}
	return 0;
}

struct Plugin {
	void *handle = nullptr;
	const void *(*where)() = nullptr;

	void follow(const char *file, const char *symbol, bool wanted) {
		if (wanted && !handle) {
			handle = dlopen(file, RTLD_NOW | RTLD_LOCAL);
			if (!handle) printf("dlopen: %s\n", dlerror());
			else where = (const void *(*)())dlsym(handle, symbol);
		} else if (!wanted && handle) {
			dlclose(handle);
			handle = nullptr;
			where = nullptr;
		}
	}
};

int main(int argc, char **argv) {
	dir = argv[1];
	setvbuf(stdout, nullptr, _IOLBF, 0);
	Plugin one, two;
	for (int tick = 0; !exists("stop"); tick++) {
		one.follow(FILE_OF("one"), "one_where", !exists("no-one"));
		two.follow(FILE_OF("two"), "two_where", exists("two"));
		const void *at[] = {app_where(), engine_where(), one.where ? one.where() : nullptr, two.where ? two.where() : nullptr};
		char same[] = "----", next = 'a';
		for (int i = 0; i < 4; i++) {
			for (int j = 0; j < i; j++)
				if (at[i] && at[i] == at[j]) same[i] = same[j];
			if (at[i] && same[i] == '-') same[i] = next++;
		}
		const char *set = getenv("SET");
		printf("tick=%d pid=%d same=%s two=%d set=%d kind=%d caught=%d\n", tick, getpid(), same, two.where != nullptr, engine_counted() + (set ? (int)strlen(set) : 0), kind(), caught());
		usleep(20000);
	}
}
