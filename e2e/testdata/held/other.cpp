int unrelated(int n) { return n; }
int unrelated2(int n) { return n; }
int (*pointer)(int) = unrelated;

int other(int n) { return pointer(n); }
