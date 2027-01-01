package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

const nestedC = `#include <stdio.h>
#include <unistd.h>
static int work(void) {
	const char *msg = "abc";
	int k = 4;
	int add(int x) { return x + k; }
	int twice(int x) {
		int half(int y) { return add(y) / 2 + k; }
		usleep(200);
		return add(x) + half(x);
	}
	int s = 0;
	for (int i = 0; i < 20; i++)
		s += twice(i);
	return s + msg[0];
}
static int apply(int (*f)(int)) { return f(1); }
int main(void) {
	const char *msg = "AB";
	int n = 5;
	int next(int x) { return n + x; }
	int seen(int x) { return next(x) + apply(next); }
	for (int i = 1; i > 0; i++) {
		printf("tick=%d work=%d next=%d seen=%d msg=%c\n", i, work(), next(1), seen(1), msg[0]);
		fflush(stdout);
	}
}
`

// gcc's functions inside of others use the frame of the one around them, which
// an old one that still runs has laid out in the old way.
func TestNestedFunctions(t *testing.T) {
	t.Parallel()
	if clang(t) {
		t.Skip("only gcc has them")
	}
	a := buildFiles(t, map[string]string{"main.c": nestedC}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "work", "577", "next", "6", "seen", "12", "msg", "A")

	a.patched(a.edit("main.c", "return x + k;", "return x + 2 * k;"), "add.1")
	a.shows("work", "697")
	a.patched(a.edit("main.c", "return x + 2 * k;", "return x + msg[1] + k;"), "add.1", "half.2", "twice.0", "work")
	a.shows("work", "3517")
	a.patched(a.edit("main.c", "return x + msg[1] + k;", "return x + msg[2] + k;"), "add.1")
	a.shows("work", "3547")

	next := "next.4"
	if runtime.GOARCH == "arm64" { // gcc gives them numbers in another order
		next = "next.3"
	}
	a.patched(a.edit("main.c", "return n + x;", "return n + 2 * x;"), next)
	a.shows("seen", "14")
	const kept = "main keeps its old code"
	said := a.edit("main.c", "return n + 2 * x;", "return msg[1] + n + x;")
	if !strings.Contains(said, kept) {
		t.Errorf("want %q, got %q", kept, said)
	}
	for range 20 {
		a.want(a.next(), "work", "3547", "next", "7", "seen", "14", "msg", "A")
	}
	a.edit("main.c", "return msg[1] + n + x;", "return msg[1] + n + 3 * x;")
	a.unrun(0, "not run since the patch: "+next)
	for range 20 {
		a.want(a.next(), "work", "3547", "next", "7", "seen", "14", "msg", "A")
	}
}

func TestOptimisedNestedFunctions(t *testing.T) {
	t.Parallel()
	if clang(t) {
		t.Skip("only gcc has them")
	}
	a := buildFiles(t, map[string]string{"main.c": nestedC}, func(string) []string { return []string{"-g", "-O2", "-fno-inline"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "work", "577", "next", "6", "seen", "12")
	said := a.edit("main.c", "return n + x;", "return msg[1] + n + x;")
	if !a.blind(said) && !strings.Contains(said, "main(), which is running") {
		t.Errorf("not refused: %s", said)
	}
	for range 20 {
		a.want(a.next(), "work", "577", "next", "6", "seen", "12")
	}
}
