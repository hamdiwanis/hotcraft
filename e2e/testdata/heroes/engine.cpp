#include "shared.h"

const char *engine_state() { return state(); }
int engine_pace() { return pace() * 1; }
void engine_frame() { hotcraft_frame(); }
