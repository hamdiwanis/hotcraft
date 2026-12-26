package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

var promises = map[string]string{
	"calls.h": `#pragma once
#define QUIET noexcept
#define THROWS 0
#define ENDS __attribute__((noreturn))
#define RETURNS 0
void quiet(int i) QUIET;
ENDS void fail(int i);
__attribute__((const)) int rate(int x);
void check(int x);
`,
	"calls.cpp": `#include "calls.h"
#include <cstdlib>
void quiet(int i) QUIET { if (THROWS && i > 0) throw i; }
ENDS void fail(int i) { if (!RETURNS || i < 0) exit(3); }
int rate(int x) { return x * 7; }
void check(int x) { if (x > 9) throw x; }
`,
	"main.cpp": `#include "calls.h"
#include <cstdio>
#include <unistd.h>
__attribute__((noinline)) void loop(int n) {
	int caught = 0, failed = 0;
	for (int i = 1; i > 0; i++) {
		try { quiet(i); } catch (int) { caught++; }
		if (RETURNS || i == 1000000000) { fail(i); failed++; }
		printf("tick=%d caught=%d failed=%d rate=%d\n", i, caught, failed, rate(n));
		fflush(stdout);
		usleep(5000);
	}
}
int main(int argc, char **) {
	try { check(argc); } catch (int) { return 1; }
	loop(argc);
}
`,
}

// A header says that a function never throws or never returns, or that it only
// computes something. A loop that runs may rely on it after that has changed.
func TestPromises(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"-O0", "-O2"} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, promises, func(string) []string { return []string{"-g", l} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			was := a.next()
			a.want(was, "caught", "0", "failed", "0", "rate", "7")
			refused := func(said, why string) {
				t.Helper()
				if !a.blind(said) && !strings.Contains(said, why) {
					t.Errorf("not refused: %s", said)
				}
				a.want(a.next(), "caught", "0", "failed", "0", "rate", "7")
			}
			const fits = "loop(int) is running, and its old code doesn't go with the new"
			throws := []string{"QUIET noexcept", "QUIET", "THROWS 0", "THROWS 1"}
			refused(a.edit("calls.h", throws...), fits)
			a.edit("calls.h", "QUIET\n", "QUIET noexcept\n", "THROWS 1", "THROWS 0")
			ends := "ENDS __attribute__((noreturn))"
			said := a.edit("calls.h", ends, "ENDS")
			if strings.Contains(said, "✓") && l != "-O0" {
				refused(a.edit("calls.h", "RETURNS 0", "RETURNS 1"), fits)
				a.edit("calls.h", "RETURNS 1", "RETURNS 0")
			}
			a.edit("calls.h", "ENDS\n", ends+"\n")

			if said = a.edit("calls.cpp", "x * 7", "x * 9"); l == "-O0" {
				a.patched(said, "rate(int)")
				a.shows("rate", "9")
			} else {
				refused(said, "")
				if strings.Contains(said, "✓") {
					t.Errorf("patched, but the loop goes on with the old result: %s", said)
				}
			}
		})
	}
}

// The same with a declaration in the source itself, after a save that was
// compiled with a precompiled header.
func TestPromiseInSource(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"lib.cpp": "void quiet(int i) noexcept { (void)i; }\n",
		"main.cpp": `#include <cstdio>
#include <unistd.h>
void quiet(int i) noexcept;
int sides;
__attribute__((noinline)) void side(int n) { sides = n > 0 ? 5 : 6; }
__attribute__((noinline)) void loop() {
	int caught = 0;
	for (int i = 1; i > 0; i++) {
		try { quiet(i); } catch (int) { caught++; }
		printf("tick=%d caught=%d side=%d\n", i, caught, sides);
		side(i);
		fflush(stdout);
		usleep(5000);
	}
}
int main(int argc, char **) {
	try { if (argc > 9) throw argc; } catch (int) { return 1; }
	loop();
}
`}, func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.shows("side", "5")
	a.patched(a.edit("main.cpp", "? 5", "? 2"), "side(int)")
	a.patched(a.edit("main.cpp", "quiet(int i) noexcept;", "quiet(int i);"), "loop()", "*")
	said := a.edit("lib.cpp", "noexcept { (void)i; }", "{ if (i) throw i; }")
	if !a.blind(said) && !strings.Contains(said, "loop() is running, and its old code doesn't go with the new") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "caught", "0")
}

// The first exception that a function throws. A compiler saw that there was
// none, and left out what catches it.
func TestNewThrow(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": `#include <cstdio>
#include <unistd.h>
int step(int a) { return a * 3; }
int wide(int a) { return a * 5; }
int once(int n) { try { return step(n); } catch (int) { return -1; } }
int check(int n) { if (n > 9) throw n; return n; }
int main(int argc, char **) {
	for (int i = 1; i > 0; i++) {
		int seen = 0;
		try { seen = wide(check(argc)); } catch (int) { seen = -1; }
		printf("tick=%d once=%d wide=%d\n", i, once(argc), seen);
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "once", "3", "wide", "5")
	a.patched(a.edit("main.cpp", "{ return a * 3; }", "{ if (a > 0) throw 1; return a * 3; }"), "step(int)", "*")
	a.shows("once", "-1")
	said := a.edit("main.cpp", "{ return a * 5; }", "{ if (a > 0) throw 1; return a * 5; }")
	if !a.blind(said) && !strings.Contains(said, "main is running, and its old code doesn't go with the new") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "once", "-1", "wide", "5")
}

// gcc doesn't align the stack for functions that need no aligned one, and
// snprintf crashes without.
func TestAligned(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": `#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

static volatile long rounds;
static volatile int digit;
static void leaf(void) { rounds++; digit = '0'; }
static void loop(void) { for (;;) leaf(); }
static void *run(void *arg) { loop(); return arg; }

int main(void) {
	pthread_t t;
	pthread_create(&t, 0, run, 0);
	for (int tick = 1;; tick++) {
		printf("tick=%d digit=%c\n", tick, digit);
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.shows("digit", "0")
	said := a.edit("main.c", "digit = '0';", `char b[64]; snprintf(b, sizeof b, "%f", 1.0 + rounds * 0); digit = b[0];`)
	if runtime.GOARCH != "amd64" || clang(t) {
		a.patched(said, "leaf")
		a.shows("digit", "1")
		return
	}
	if !a.blind(said) && !strings.Contains(said, "run is running, and its old code doesn't go with the new") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "digit", "0")
}

// gcc can optimise only some functions of a file.
func TestPragma(t *testing.T) {
	t.Parallel()
	for name, how := range map[string][2]string{"pragma": {"#pragma GCC optimize(\"O2\")\n", ""}, "attribute": {"", "__attribute__((optimize(\"O2\")))"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": `#include <cstdio>
#include <unistd.h>
static int last;
` + how[0] + how[1] + ` __attribute__((noinline)) static int leaf(int x) { return x * 3 + 1; }
` + how[1] + ` __attribute__((noinline)) static void loop(int n) {
	int wrong = 0;
	for (int i = 1; i > 0; i++) {
		int a = i & 7, b = a * 5, c = b ^ 3, d = c + a;
		int v = leaf(n);
		if (a != (i & 7) || b != a * 5 || c != (b ^ 3) || d != c + a) wrong++;
		printf("tick=%d leaf=%d a=%d b=%d c=%d d=%d wrong=%d\n", i, v, a, b, c, d, wrong);
		fflush(stdout);
		usleep(5000);
	}
}
int main(int argc, char **) { loop(argc); }
`}, func(string) []string {
				return []string{"-g", "-O0", "-Wno-unknown-pragmas", "-Wno-ignored-attributes", "-Wno-unknown-attributes"}
			})
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "leaf", "4")
			said := a.edit("main.cpp", "{ return x * 3 + 1; }", clobbers)
			st := a.next()
			switch {
			case strings.Contains(said, "✓"):
				st = a.see("leaf", "3")
			case !a.blind(said) && !strings.Contains(said, "loop(int) is running, and its old code doesn't go with the new"):
				t.Errorf("not refused: %s", said)
			}
			a.right(st)
		})
	}
}

// There, gcc knows which registers a function leaves alone. With hotcraft's own
// options they are others.
func TestPragmaCaller(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": `#include <cstdio>
#include <unistd.h>
static int last;
#pragma GCC push_options
#pragma GCC optimize("O2")
__attribute__((noinline)) int leaf(int x) { return x * 3 + 1; }
__attribute__((noinline)) int sum(int n, int a, int b, int c) {
	return leaf(n) + a * 100 + b * 10000 + c * 1000000;
}
#pragma GCC pop_options
int main(int argc, char **) {
	for (int i = 1; i > 0; i++) {
		printf("tick=%d sum=%d\n", i, sum(argc, argc + 6, argc + 5, argc + 14));
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0", "-Wno-unknown-pragmas"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "sum", "15060704")
	said := a.edit("main.cpp", "{ return x * 3 + 1; }", clobbers)
	if a.blind(said) {
		return
	}
	a.patched(said, "leaf(int)", "*")
	a.shows("sum", "15060703")
	a.want(a.next(), "sum", "15060703")
}

func (a *app) right(st state) {
	a.t.Helper()
	i := st.num("tick") & 7
	b := i * 5
	c := b ^ 3
	a.want(st, "wrong", "0", "a", itoa(i), "b", itoa(b), "c", itoa(c), "d", itoa(c+i))
}

// gcc moves a handler for exceptions out of its function. A loop there is
// still that function's.
func TestLoopInHandler(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": `#include <cstdio>
#include <unistd.h>
__attribute__((noinline)) static void fails(int n) { if (n > 0) throw n; }
__attribute__((noinline)) void loop(int n) {
	try {
		fails(n);
	} catch (int) {
		for (int i = 1; i > 0; i++) {
			printf("tick=%d value=%d\n", i, n * 3);
			fflush(stdout);
			usleep(5000);
		}
	}
}
int main(int argc, char **) { loop(argc); }
`}, func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	said := a.edit("main.cpp", "n * 3", "n * 4")
	if a.blind(said) || a.signals() {
		return
	}
	a.patched(said, "loop(int)", "*")
	a.poll("the hint about loop", func() bool {
		return strings.Contains(strings.Join(a.snapshot(&a.notes), "\n"), "still running its old code: loop(int)")
	})
	a.want(a.next(), "value", "3")
}
