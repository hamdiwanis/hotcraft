#include "fn.h"
#include <cstdio>
#include <typeinfo>
#include <unistd.h>

Fn *other(Fn *to, int a);

int version() { return 0; }
int calls;

struct Button {
	Fn click = [](int x) { return x + 7071; };
};

Fn outside = [](int x) { return x * 3 + 7061; };

template <class T> Fn *any(Fn *to, T a) {
	*to++ = [a](int x) { return x + a + 7051; };
	return to;
}

Fn *make(Fn *to, int a, long b) {
	*to++ = [a](int x) { return x + a + 7001; };
	*to++ = [a](int x) { return x * a + 7002; };
	*to++ = [b](int x) { return x + b + 7003; };
	*to++ = [a, b](int x) { return (x ^ a ^ b) + 7004; };
	return to;
}

Fn *more(Fn *to, int a) {
	*to++ = [a](int x) { return x - a + 7011; };
	*to++ = [a](int x) { static int n; calls = ++n; return x + a + 7012; };
	return to;
}

// Keeps the closures that each version made. Prints what they return, and of
// each the first one that has the same type.
int main() {
	static Fn made[60][50];
	int n = 0, seen = -1;
	for (int tick = 1; tick < 1000000; tick++) {
		if (int v = version(); v != seen && n < 60) {
			seen = v;
			Fn *to = made[n++];
			to = make(to, 0, 0);
			to = more(to, 0);
			to = any(to, 0);
			*to++ = outside;
			*to++ = Button().click;
			to = shared(to, 0);
			to = other(to, 0);
		}
		static char line[60000];
		char *p = line + sprintf(line, "tick=%d version=%d pid=%d", tick, seen, (int)getpid());
		Fn *all = made[0], *end = made[n];
		for (Fn *f = all; f < end; f++) {
			if ((f - all) % 50 == 0) p += sprintf(p, " g%d=", (int)(f - all) / 50);
			if (!*f) continue;
			Fn *same = all;
			while (!*same || same->target_type() != f->target_type()) same++;
			p += sprintf(p, "%d:%d,", (*f)(0), (int)(same - all));
		}
		printf("%s calls=%d\n", line, calls);
		fflush(stdout);
		usleep(20000);
	}
}
