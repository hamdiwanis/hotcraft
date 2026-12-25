struct point {
	int x, y;
};
extern struct point origin;

static int one = 1;
int *step = &one;

int c_total(void) {
	static int n = 1000;
	n += *step;
	return n + origin.x + origin.y;
}
