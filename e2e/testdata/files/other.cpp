#include "app.h"

static int counter = 500;
static Shape shape = {7};

int other_bump() {
	counter += 1;
	return counter;
}

int other_scaled() { return scale(shape.side); }
