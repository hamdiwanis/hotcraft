#include "shared.h"

extern "C" __attribute__((visibility("default"))) const char *plugin_state() { return state(); }

extern "C" __attribute__((visibility("default"))) int plugin_pace() { return pace() * 1; }
