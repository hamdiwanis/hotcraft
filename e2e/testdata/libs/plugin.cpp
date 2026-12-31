#include "shared.h"
#include <stdexcept>

static int counter = 900;
#if !defined __APPLE__ || defined STAYS
#define EACH_THREAD thread_local
#else // or macOS never unloads the library
#define EACH_THREAD
#endif
static EACH_THREAD int own_tls = 70;

static Part part = {4};

struct Named {
	std::string text;
	~Named();
};

int destroyed = 0;

Named::~Named() { destroyed++; }

extern "C" int plugin_tick() {
	counter++;
	own_tls++;
	return counter * 10 + 1;
}

extern "C" int plugin_tls() { return own_tls; }

extern "C" const char *plugin_name() {
	static Named n{"plugin-v1"};
	return n.text.c_str();
}

extern "C" int plugin_press() { return 10; }

extern "C" int plugin_part() { return part.size; }

extern "C" int plugin_risky(int x) {
	if (x % 2) throw std::out_of_range("plugin");
	return engine_scaled();
}

extern "C" const char *plugin_common() { return common_name(); }
