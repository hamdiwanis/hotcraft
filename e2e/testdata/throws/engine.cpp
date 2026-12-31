#include "step.h"

extern "C" {
int engine_throws(Step *) { throw Error{1}; }

int engine_passes(Step *s) {
	Tidy t{s->tidied, 1};
	return s->next->go(s->next);
}

int engine_catches(Step *s) {
	try {
		return s->next->go(s->next);
	} catch (const Error &e) {
		return e.code + 0;
	}
}
}
