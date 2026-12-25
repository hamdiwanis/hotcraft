static int counter = 90;
long sum = 0;

static long bump(long n) {
	static int calls = 0;
	calls++;
	return n + 1;
}

__attribute__((weak)) int more_c(void) { return 0; }

int c_next(void) {
	sum = bump(sum);
	return ++counter + more_c();
}
