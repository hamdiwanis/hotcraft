#include "whole.h"
#include <stdexcept>

static int hidden = 5;
static int noted = note("one");
Point origin;
static Dog dog;

std::string Dog::noise() const { return "wuff"; }

int first() {
	static int calls = 100;
	hidden++;
	return calls++ + hidden + noted + (int)Count<int>::all.size() + visits(1);
}

std::string zoo() {
	const Animal &a = dog;
	return a.noise() + std::to_string(a.legs);
}

// MORE ONE
