package e2e

import (
	"os"
	"strings"
	"testing"
)

func TestConstsOfOtherFiles(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "consts")
	pid := a.next()["pid"]
	a.patched(a.edit("table.c", "limits[3] = {1, 2, 3}", "limits[3] = {1, 2, 30}"), "sum")
	a.want(a.next(), "sum", "33", "count", "6")
	a.patched(a.edit("table.c", "longer[] = {1, 2, 3}", "longer[] = {1, 2, 3, 4}"), "count")
	a.want(a.next(), "sum", "33", "count", "10")
	a.patched(a.edit("table.c", "longer[] = {1, 2, 3, 4}", "longer[] = {1, 2, 4}"), "count")
	a.want(a.next(), "sum", "33", "count", "7")
	a.patched(a.edit("table.c", `{"one", twice}`, `{"two", thrice}`), "call", "name")
	a.want(a.next(), "name", "two", "call", "30")
	a.patched(a.edit("table.c", "return 3 * n", "return 4 * n"), "thrice")
	a.patched(a.edit("main.c", "entries[0]->fn(10)", "entries[0]->fn(100)"), "call")
	a.want(a.next(), "sum", "33", "count", "7", "call", "400", "pid", pid)

	// Nothing changes the pointer to it, so that follows.
	a.patched(a.edit("table.c", "held = 5", "held = 6"), "hold")
	a.want(a.next(), "hold", "6", "pid", pid)
	a.patched(a.edit("main.c", "return *holder;", "if (*holder < 0) holder = 0; return *holder;"), "hold")
	a.refused(a.edit("table.c", "held = 6", "held = 7"), "holder holds the address of held, which moves")
	a.want(a.next(), "hold", "6", "pid", pid)
}

func TestStoredPointersToConsts(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "pointers")
	pid := a.next()["pid"]
	for _, c := range []struct{ old, new, why string }{
		{"table = {twice, 1}", "table = {twice, 2}", "registered points to table, which changed"},
		{"boxed[2] = {1, 1}", "boxed[2] = {1, 2}", "the program has stored a pointer to boxed, which changed"},
		{"own = 1", "own = 2", "the program has stored a pointer to own, which changed"},
		{"packed[2] = {1, 1}", "packed[2] = {1, 2}", "the program has stored a pointer to packed, which changed"},
		{"tagged[2] = {1, 1}", "tagged[2] = {1, 2}", "the program has stored a pointer to tagged, which changed"},
	} {
		if said := a.edit("main.c", c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
			t.Errorf("want %q, got %q", c.why, said)
		}
		a.want(a.next(), "use", "2", "box", "1", "own", "1", "packed", "1", "tagged", "1", "pid", pid)
		a.edit("main.c", c.new, c.old)
	}
	for i := 1; i < 6; i++ {
		a.patched(a.edit("main.c", "passed = "+itoa(i), "passed = "+itoa(i+1)), "step")
		a.next()
		a.want(a.next(), "shown", itoa(i+1), "pid", pid)
	}

	a.patched(a.edit("main.c", "static int use(void) { ", "static const int extra = 1;\nstatic const int *again;\nstatic int use(void) {\n  again = &extra;\n  "), "use")
	a.next()
	if said := a.edit("main.c", "extra = 1", "extra = 2"); !strings.Contains(said, "again points to extra, which changed") {
		t.Errorf("a pointer that an edit added: %q", said)
	}
}

func startTables(t *testing.T, cpp bool, options ...string) *app {
	t.Helper()
	files := sources(t, "tables")
	if cpp {
		for n, text := range files {
			if base, ok := strings.CutSuffix(n, ".c"); ok {
				delete(files, n)
				files[base+".cpp"] = text
			}
		}
	}
	a := buildFiles(t, files, func(string) []string { return options })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	return a
}

// A constant table can get more or fewer rows. An index that the program kept
// finds a zero where a row was.
func TestTables(t *testing.T) {
	t.Parallel()
	for _, ext := range []string{".c", ".cpp"} {
		for _, level := range []string{"-O0", "-O2"} {
			t.Run(ext[1:]+level, func(t *testing.T) {
				t.Parallel()
				a := startTables(t, ext == ".cpp", "-g", level)
				first := a.next()
				a.want(first, "in", "60", "header", "3", "more", "506", "names", "ab", "title", "old4", "cells", "14", "pick", "9", "hold", "8")
				same := []string{"pid", first["pid"], "pick", "9", "hold", "8"}
				check := func(said string, pairs ...string) {
					t.Helper()
					a.patched(said, "*")
					a.want(a.next(), append(pairs, same...)...)
				}
				check(a.edit("main"+ext, "steps[] = {10, 20, 30}", "steps[] = {10, 25, 30, 40, 50, 60}"), "in", "215")
				check(a.edit("main"+ext, "steps[] = {10, 25, 30, 40, 50, 60}", "steps[] = {10}"), "in", "10")
				check(a.edit("main"+ext, "steps[] = {10}", "steps[] = {10, 20, 30, 40}"), "in", "100")
				check(a.edit("main"+ext, `{"a", "b"}`, `{"a", "x", "b"}`), "names", "axb")
				check(a.edit("more"+ext, `title[] = "old"`, `title[] = "a_longer_one"`), "title", "a_longer_one13")
				check(a.edit("more"+ext, `title[] = "a_longer_one"`, `title[] = "s"`), "title", "s2")
				check(a.edit("main"+ext, "{{1, 2}, {3, 4}}", "{{1, 2}, {3, 4}, {5, 6}}"), "cells", "44")
				check(a.edit("table.h", "{1, 2, 3}", "{1, 2, 3, 4}"), "header", "4", "more", "510")
				check(a.edit("table"+ext, `{"three", thrice}`, `{"three", thrice}, {"again", twice}`), "more", "710")
				check(a.edit("table"+ext, `, {"three", thrice}, {"again", twice}`, ""), "more", "210")
				a.patched(a.edit("main"+ext, "beats[] = {1, 1}", "beats[] = {1, 1, 1, 1, 1}"), "*")
				a.poll("the thread", func() bool { return a.next()["beat"] == "5" })
				a.patched(a.edit("main"+ext, "beats[] = {1, 1, 1, 1, 1}", "beats[] = {3}"), "*")
				a.poll("the thread", func() bool { return a.next()["beat"] == "3" })
				a.want(a.next(), same...)

				a.patched(a.edit("main"+ext, "slots[] = {7, 8, 9}", "slots[] = {7, 8}"), "*")
				now := a.next()
				a.want(now, "pid", first["pid"], "pick", "0", "in", "100")
				a.patched(a.edit("main"+ext, "slots[] = {7, 8}", "slots[] = {6, 5}"), "*")
				a.want(a.next(), "pick", "0")
				a.patched(a.edit("main"+ext, "slots[] = {6, 5}", "slots[] = {7, 8, 9, 10, 11}"), "*")
				a.want(a.next(), "pid", first["pid"], "pick", "9")

				for _, e := range [][3]string{
					{"held[] = {5, 6}", "held[] = {5, 6, 7}", "holder"},
					{"levels[] = {1, 2}", "levels[] = {1, 2, 3}", "the type of levels changed"},
				} {
					if level == "-O0" { // hcc sees that the program only reads them
						check(a.edit("main"+ext, e[0], e[1]))
						continue
					}
					a.refused(a.edit("main"+ext, e[0], e[1]), e[2])
					a.want(a.next(), "pid", first["pid"], "hold", "8")
					a.edit("main"+ext, e[1], e[0])
				}
				if level == "-O2" && !a.signals() { // gcc makes one table of two that are equal
					a.patched(a.edit("main"+ext, "return left(n) / 9 + right", "return right"), "sides", "*")
					a.want(a.next(), "pid", first["pid"], "sides", "1")
					a.patched(a.edit("main"+ext, "return right", "return left(n) / 9 + right"), "sides", "*")
					a.want(a.next(), "pid", first["pid"], "sides", "1")
				}
				a.restart()
				a.want(a.next(), "in", "100", "names", "axb", "title", "s2", "cells", "44", "header", "4", "more", "210", "pick", "11")
			})
		}
	}
}

// An array that is set up at the start is a variable, even if it is const.
func TestTableSetUpAtStart(t *testing.T) {
	t.Parallel()
	files := map[string]string{"main.cpp": `#include <cstdio>
#include <unistd.h>
static int five() { return 5; }
static const int table[] = {five(), 1};
static int sum() { int all = 0; for (int n : table) all += n; return all; }
int main() { for (int tick = 1;; tick++) { printf("tick=%d pid=%d sum=%d\n", tick, getpid(), sum()); fflush(stdout); usleep(20000); } }
`}
	a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.refused(a.edit("main.cpp", "{five(), 1}", "{five(), 1, 2}"), "of table changed")
	a.want(a.next(), "sum", "6")
}

func TestConstsManyAreas(t *testing.T) {
	t.Parallel()
	a := scratch(t, map[string]string{"main.cpp": `#include <cstdio>
#include <pthread.h>
#include <sys/mman.h>
#include <unistd.h>
static const int kinds[] = {0, 1};
int kind(int n) { return kinds[n > 0]; }
static void *other(void *) { for (;;) usleep(1000); }
int main() {
  const size_t page = getpagesize(), areas = 20000;
  char *all = (char *)mmap(0, 2 * areas * page, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANON, -1, 0);
  for (size_t i = 0; i < areas; i++)
    if (mprotect(all + 2 * i * page, page, PROT_NONE)) return 1;
  pthread_t t;
  pthread_create(&t, 0, other, 0);
  for (int n = 1;; n++) {
    std::printf("n=%d kind=%d\n", n, kind(n));
    std::fflush(stdout);
    usleep(20000);
  }
}
`})
	a.made("", "CXX -g -O0 -pthread -o main.o -c main.cpp", "CXX -g -O0 -pthread -o app main.o")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "kind", "1")
	a.patched(a.edit("main.cpp", "{0, 1}", "{0, 2}"), "kind(int)")
	a.want(a.next(), "kind", "2")
}
