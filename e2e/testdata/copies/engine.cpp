#include "shared.h"

static int counted = 0;

int engine_count() { return ++counted; }

int engine_counted() { return counted; }

const void *engine_where() { return nullptr; }

Base *engine_make() { return nullptr; }

void engine_fail() {}
