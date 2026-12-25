#include "shared.h"
#include <csignal>
#include <cstdio>
#include <ctime>
#include <dlfcn.h>
#include <string>
#include <unistd.h>

#ifdef __APPLE__
#define PLUGIN "@rpath/libplugin.dylib"
#else
#define PLUGIN "libplugin.so"
#endif

static std::string dir;
static void *plugin;
static int (*value)();
static volatile sig_atomic_t more;

static int own() { return 1; }

static bool asked(const std::string &what) { return access((dir + "/" + what).c_str(), F_OK) == 0; }

static void print(const std::string &name, int n) {
	timespec t;
	clock_gettime(CLOCK_REALTIME, &t);
	char line[200];
	int a = own(), b = power(), c = value ? value() : 0;
	int len = snprintf(line, sizeof line, "name=%s pid=%d n=%d own=%d power=%d plugin=%d t=%ld\n", name.c_str(), (int)getpid(), n, a, b, c, t.tv_sec * 1000L + t.tv_nsec / 1000000);
	if (write(1, line, len) != len) _exit(1);
}

static void start(const char *name);

static void work(const std::string &name) {
	for (int n = 1;; n++) {
		if (!plugin && asked(name + ".load")) {
			plugin = dlopen(PLUGIN, RTLD_NOW | RTLD_GLOBAL);
			if (!plugin) printf("dlopen: %s\n", dlerror());
			value = (int (*)())dlsym(plugin, "plugin_value");
		}
		if (plugin && asked(name + ".close")) {
			dlclose(plugin);
			plugin = nullptr;
			value = nullptr;
		}
		if (more) {
			more = 0;
			start("late");
		}
		print(name, n);
		usleep(10000);
	}
}

static void start(const char *name) {
	if (fork()) return;
	signal(SIGUSR1, SIG_DFL);
	work(name);
}

int main(int, char **argv) {
	dir = argv[1];
	signal(SIGUSR1, [](int) { more = 1; });
	if (asked("forks")) {
		start("early");
		start("loner");
	}
	work(argv[2]);
}
