#pragma once

struct Base {
	virtual ~Base() {}
};

int engine_count();
int engine_counted();
const void *engine_where();
Base *engine_make();
void engine_fail();

struct Any {};
