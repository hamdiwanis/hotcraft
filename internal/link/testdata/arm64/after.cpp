int outside(int);
int total = 5;
thread_local int calls;
static int count;
static const double scale[] = {0.5, 1.5};

const char *first() { return "another first"; }
const char *label() { return "label"; }
double factor(int i) { return scale[i & 1] * 0.1; }
static int inner(int x) { return x + 1; }

int step(int x) {
	count += x;
	calls++;
	return outside(total + count) + inner(x);
}

int guarded(int x) {
	try {
		return outside(x) + 1;
	} catch (int e) {
		return e;
	}
}

int (*pointer())(int) { return inner; }
