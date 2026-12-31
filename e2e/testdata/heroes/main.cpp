#include "shared.h"
#include <dlfcn.h>
#include <string>
#include <unistd.h>

static int app_pace() { return pace() * 1; }

int main(int, char **argv) {
	std::string dir = argv[1];
	void *plugin = nullptr;
	int torn = 0;
	for (int tick = 1; access((dir + "/quit").c_str(), F_OK); tick++) {
		bool load = !access((dir + "/load").c_str(), F_OK);
		const char *said = "";
		if (load && !plugin) {
			plugin = dlopen((dir + "/" + PLUGIN).c_str(), RTLD_NOW);
		} else if (!load && plugin) {
			dlclose(plugin);
			plugin = nullptr;
		}
		if (plugin) said = ((const char *(*)())dlsym(plugin, "plugin_state"))();
		int pace = app_pace();
		for (int i = 0; i < 1000; i++) torn += engine_pace() != pace || app_pace() != pace;
		std::printf("tick=%d pid=%d app=%s engine=%s tools=%s plugin=%s pace=%d torn=%d\n", tick, getpid(), state(), engine_state(), tools_state(), said, pace, torn);
		std::fflush(stdout);
		engine_frame();
		usleep(10000);
	}
}
