#include "shared.h"

extern "C" __attribute__((visibility("default"))) const char *plugin_state() { return state(); }
