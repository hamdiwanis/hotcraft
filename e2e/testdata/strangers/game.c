int inner(int n) { return n + 1; }

int step(int n) { return inner(n) * 10; }

int hook(int n) { return n + 5; }

int outer(int n) { return inner(n); }
