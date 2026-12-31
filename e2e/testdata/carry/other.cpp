#include "carry.h"

extern game::Hero constant;

#ifdef REFUSED
struct Twin {
	long far;
};
static Twin twin;
thread_local game::Slime mine;

long use() { return twin.far + mine.hp; }
#endif

int extra(const game::Hero &hero) { return hero.x * 0; }
int count_sides(game::Shape &shape) { return shape.sides(); }
bool is_constant(const game::Hero *hero) { return hero == &constant; }
