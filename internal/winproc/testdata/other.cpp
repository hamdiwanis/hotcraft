static int calls;

static int helper(int x) { return x * 2; }

int twice(int x) {
	calls += 10;
	return helper(x);
}

int count_of_other() { return calls; }

int single(int x) { return x - 9; }
int again(int x) { return x - 9; }
static int hidden(int x) { return x - 7; }
int shown(int x) { return x - 7; }

int all_of_them(int x) { return single(x) + again(x) + hidden(x) + shown(x); }
int (*volatile keep)(int) = all_of_them;
