static int next_id = 7;
static int counter = 90;

int c_next(void) {
	static int n = 0;
	n++;
	counter++;
	return next_id * 1000 + n;
}

const char *c_name(void) { return "c1"; }
