#include "shared.h"
#include <atomic>
#include <csignal>
#include <cstdio>
#include <cstdlib>
#include <dlfcn.h>
#include <fcntl.h>
#include <stdexcept>
#include <sys/mman.h>
#include <thread>
#include <unistd.h>
#include <vector>

static int counter = 0; // engine.cpp has one too
static std::string dir;

static int guard(int (*f)(int), int x) {
	try {
		return f(x);
	} catch (const std::out_of_range &e) {
		return -2;
	} catch (const std::exception &e) {
		return -1;
	}
}

int app_tally() { return ++tally(); }

int extra() { return 0; }

static bool exists(const char *name) { return access((dir + "/" + name).c_str(), F_OK) == 0; }

#ifdef __APPLE__
#define PLUGIN "@rpath/libplugin.dylib"
#define ENGINE "@rpath/libengine.dylib"
#else
#define ENGINE "libengine.so"
#define PLUGIN "libplugin.so"
#endif

struct Plugin {
	void *handle = nullptr;
	int (*tick)() = nullptr, (*tls)() = nullptr, (*press)() = nullptr, (*part)() = nullptr, (*risky)(int) = nullptr;
	const char *(*name)() = nullptr, *(*common)() = nullptr;

	template <class F> void find(F &f, const char *symbol) { f = (F)dlsym(handle, symbol); }

	bool open() {
		handle = dlopen(PLUGIN, RTLD_NOW | RTLD_LOCAL);
		if (!handle) {
			printf("dlopen: %s\n", dlerror());
			return false;
		}
		find(tick, "plugin_tick");
		find(tls, "plugin_tls");
		find(press, "plugin_press");
		find(part, "plugin_part");
		find(risky, "plugin_risky");
		find(name, "plugin_name");
		find(common, "plugin_common");
		return true;
	}

	const long *close() {
		Dl_info info;
		dladdr((void *)tick, &info);
		dlclose(handle);
		handle = nullptr;
		if (exists("leave")) return nullptr;
		void *p = mmap(info.dli_fbase, 65536, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
		if (p != info.dli_fbase) printf("the plugin is still there\n");
		return (const long *)p;
	}
};

static std::atomic<bool> stop{false};
static std::atomic<int> loads{0}, old{0};

static void churn() {
	while (!stop) {
		Plugin p;
		if (!p.open()) break;
		for (int i = 0; i < 50; i++)
			if (p.tick() % 10 == 1) old++;
		dlclose(p.handle);
		loads++;
	}
}

static std::atomic<int> closes{0}, unclosed{0};

static void open_and_close() {
	while (!stop) {
		void *again = dlopen(ENGINE, RTLD_NOW);
		if (!again) break;
		dlclose(again);
		closes++;
		usleep(100);
	}
}

static void close_many() {
	std::vector<void *> all;
	while (void *h = dlopen((dir + "/many/" + std::to_string(all.size())).c_str(), RTLD_NOW)) all.push_back(h);
	unclosed = (int)all.size();
	while (!stop && !exists("compiled")) usleep(1000);
	for (void *h : all) {
		dlclose(h);
		unclosed--;
		usleep(2000);
	}
}

static volatile sig_atomic_t asked;

static void on_term(int) { asked = 1; }

int main(int argc, char **argv) {
	dir = argv[1];
	if (getenv("LAST")) signal(SIGTERM, on_term);
	if (getenv("TAKE FILES"))
		for (int fd = 3, null = open("/dev/null", O_WRONLY); fd < 64; fd++) dup2(null, fd);
	Shape *shape = engine_shape();
	Plugin plugin;
	const long *place = nullptr;
	std::thread other;
	int pressed = 0;
	for (int tick = 1; !exists("stop") && !asked; tick++) {
		counter += 1;
		if (!other.joinable() && exists("churn")) other = std::thread(churn);
		if (!other.joinable() && exists("open and close")) other = std::thread(open_and_close);
		if (!other.joinable() && exists("close many")) other = std::thread(close_many);
		if (!plugin.handle && exists("load")) plugin.open();
		if (plugin.handle && !exists("load")) place = plugin.close();
		if (exists("press") && !unlink((dir + "/press").c_str())) pressed += engine_press() + (plugin.handle ? plugin.press() : 0);
		int spoiled = 0;
		for (int i = 0; place && i < 8192; i++) spoiled += place[i] != 0;
		int engine = engine_tick(), mine = app_tally();
		printf("tick=%d pid=%d counter=%d engine=%d total=%d/%d tls=%d/%d area=%d risky=%d/%d guarded=%d scaled=%d/%d tally=%d/%d extra=%d common=%s/%s", tick, (int)getpid(), counter,
		       engine, engine_total, engine_total_seen(), engine_tls, engine_tls_seen(), shape->area(), guard(engine_risky, 1),
		       guard(engine_risky, 2), engine_guarded(3), scale(7), engine_scaled(), mine, engine_tally(), extra(), common_name(), engine_common());
		if (plugin.handle) {
			int now = plugin.tick();
			printf(" plugin=%d ptls=%d pname=%s part=%d prisky=%d/%d pcommon=%s", now, plugin.tls(), plugin.name(), plugin.part(), guard(plugin.risky, 1),
			       guard(plugin.risky, 2), plugin.common());
		}
		printf(" pressed=%d spoiled=%d loads=%d old=%d closes=%d unclosed=%d\n", pressed, spoiled, loads.load(), old.load(), closes.load(), unclosed.load());
		fflush(stdout);
		usleep(5000);
	}
	if (asked && !plugin.handle) plugin.open();
	stop = true;
	if (other.joinable()) other.join();
	if (plugin.handle) plugin.close();
	printf("bye\n");
}
