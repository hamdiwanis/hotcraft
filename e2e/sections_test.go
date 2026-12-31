package e2e

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// TestSections has what a linker puts together itself: a list out of several
// variables, one variable out of several, and a function with its thunk.
func TestSections(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("sections of ELF")
	}
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"list.c": `struct command { int id, key; };
static const struct command first __attribute__((section("commands"), used)) = {1, 2};
static const struct command second __attribute__((section("commands"), used)) = {3, 4};
extern const struct command __start_commands[], __stop_commands[];
int list(void) {
  int all = 0;
  for (const struct command *c = __start_commands; c < __stop_commands; c++) all = all * 100 + c->id * 10 + c->key;
  return all;
}
`,
		"one.c":   "int total;\nint one(void) { return 1; }\n",
		"other.c": "int total;\nint other(void) { return 2; }\n",
		"shape.cpp": `struct Base { virtual int area() { return 2; } int y = 3; };
struct Shape : virtual Base { int area() override { return y + z; } int z = 5; };
static Shape shape;
static Base *base = &shape;
int area() { return base->area(); }
`,
		"pages.c": "#include <stdint.h>\n#include <sys/mman.h>\nint pages(void) { return 1; }\n",
		"main.cpp": `#include <cstdio>
#include <unistd.h>
extern "C" { int list(void); int one(void); int other(void); int pages(void); }
int area();
int main() {
  for (int tick = 1;; tick++) {
    printf("tick=%d list=%d one=%d other=%d area=%d pages=%d\n", tick, list(), one(), other(), area(), pages());
    fflush(stdout);
    usleep(5000);
  }
}
`}, func(name string) []string {
		if name == "one.c" || name == "other.c" {
			return []string{"-g", "-O0", "-fcommon"}
		}
		return []string{"-g", "-O0"}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "list", "1234", "one", "1", "other", "2", "area", "8", "pages", "1")

	a.patched(a.edit("shape.cpp", "y + z", "y * z"), "Shape::area()")
	a.want(a.next(), "area", "15")

	a.edit("other.c", "int total;", "int total, fresh;", "return 2", "return fresh")
	a.want(a.next(), "other", "0")
	a.patched(a.edit("one.c", "int total;", "int total, fresh;", "return 1", "fresh = 7; return fresh"), "one")
	a.next()
	a.want(a.next(), "one", "7", "other", "7")

	a.patched(a.edit("pages.c", "return 1;", "static int calls; calls++; return 2;"), "pages")
	a.patched(a.edit("pages.c", "static int calls; calls++; return 2;", `static int calls; calls++;
	static _Alignas(16384) char page[16384];
	static _Alignas(128) char line[3];
	return (uintptr_t)page % 16384 || (uintptr_t)line % 128 || mprotect(page, sizeof page, PROT_READ | PROT_WRITE) ? -1 : 3;`), "pages")
	a.want(a.next(), "pages", "3")

	restart := func() {
		from := len(a.snapshot(&a.log))
		a.cmd.Process.Signal(syscall.SIGQUIT)
		if said := a.waitLogFrom(from, "restarted"); !strings.Contains(said, "● restarted") {
			t.Errorf("no restart: %s", said)
		}
		a.next()
	}
	restart()
	a.want(a.next(), "list", "1234", "one", "7", "other", "7", "area", "15", "pages", "3")
	a.patched(a.edit("shape.cpp", "y * z", "y * z + 1"), "Shape::area()")
	a.want(a.next(), "area", "16")
	a.refused(a.edit("shape.cpp", "int z = 5;", "int z = 5; virtual int more() { return 1; }"), "Shape")
	restart()
	a.want(a.next(), "area", "16")
	a.patched(a.edit("shape.cpp", "y * z + 1", "y * z + 2"), "Shape::area()")
	a.want(a.next(), "area", "17")

	a.refused(a.edit("list.c", "{1, 2}", "{5, 2}"), "list.c changes what the linker collects in a section")
	a.want(a.next(), "list", "1234")
}

// TestModels has programs whose code reaches its data by 64-bit distances.
func TestModels(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("x86-64 on Linux")
	}
	const program = `#include <stdio.h>
#include <unistd.h>
static char big[100000];
int shown = 3;
static const int table[30000] = {5, 6};
static int step(int n) { return n + 1; }
static const char *name(void) { return "first"; }
static int second(void) { return table[1]; }
int main(void) {
  static int turns;
  for (int tick = 1;; tick++) {
    big[99999]++;
    turns++;
    printf("tick=%d step=%d name=%s table=%d shown=%d turns=%d\n", tick, step(1), name(), second(), shown, turns - tick);
    fflush(stdout);
    usleep(5000);
  }
}
`
	for _, model := range []string{"medium", "large"} {
		t.Run(model, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.c": program}, func(string) []string { return []string{"-g", "-O0", "-mcmodel=" + model} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "step", "2", "name", "first", "table", "6")
			a.patched(a.edit("main.c", "return n + 1;", "static char more[70000]; more[69999] = 4; big[5] = 2; return n + more[69999] + big[5] + shown;", `"first"`, `"second"`), "name", "step")
			a.want(a.next(), "step", "10", "name", "second", "table", "6")
			a.patched(a.edit("main.c", "{5, 6}", "{5, 7}"), "second")
			a.want(a.next(), "table", "7", "turns", "0", "shown", "3")
		})
	}
}
