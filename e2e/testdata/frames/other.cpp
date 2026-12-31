#include "frames.h"
#include "hotcraft.h"
#include <unistd.h>

int second() { return 1; }

HOTCRAFT_BEFORE_PATCH(a_other) { say("a_other,"); }
HOTCRAFT_AFTER_PATCH(c_other) { say("c_other:%d:%s;", second(), place()); }

// EXTRA
