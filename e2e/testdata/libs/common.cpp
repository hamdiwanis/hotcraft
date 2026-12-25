#include "shared.h"

#ifndef WHERE
#define WHERE "app"
#endif

static int calls = 0;

const char *common_name() {
	calls++;
	return calls > 0 ? WHERE "-v1" : "lost";
}
