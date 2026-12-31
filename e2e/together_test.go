package e2e

import (
	"maps"
	"strings"
	"testing"
)

var levelFiles = map[string]string{
	"level.h": "struct level { int size; int (*open)(int); };\nextern const struct level levels[2];\nextern const int limits[];\n",
	"level.c": `#include "level.h"
static int one(int n) { return n + 1; }
static int two(int n) { return n + 2; }
const struct level levels[2] = {{10, one}, {20, two}};
const int limits[2] = {1, 2};
`,
	"main.c": `#include <stdio.h>
#include <unistd.h>
#include "level.h"

static int size(int n) { return levels[n].size; }
static int enter(int n) { return levels[n].open(n); }

int main(void) {
	const int *held = limits;
	int tick = 0;
	for (;;) {
		usleep(3000);
		tick++;
		printf("tick=%d pid=%d limit=%d size=%d enter=%d\n", tick, (int)getpid(), held[1], size(1), enter(0));
		fflush(stdout);
	}
}
`,
}

func startLevels(t *testing.T, build bool, edits ...string) *app {
	t.Helper()
	files := maps.Clone(levelFiles)
	files["main.c"] = strings.NewReplacer(edits...).Replace(files["main.c"])
	a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
	if build {
		a.startBuild()
	} else {
		a.start("off", nil)
	}
	return a
}

// A running loop that got the address of a constant before it began goes on
// with the old one, although its own code is the same.
func TestLoopConst(t *testing.T) {
	t.Parallel()
	a := startLevels(t, false)
	before := a.next()
	said := a.edit("level.c", "limits[2] = {1, 2}", "limits[2] = {1, 3}")
	if strings.Contains(said, "patched") || !strings.Contains(said, "main keeps its old code") {
		t.Errorf("the loop has the old constant, but: %s", said)
	}
	a.want(a.next(), "limit", "2", "pid", before["pid"])

	a = startLevels(t, false, "held[1]", "limits[1]", "\tconst int *held = limits;\n", "")
	before = a.next()
	a.moves("level.c", "limits[2] = {1, 2}", "limits[2] = {1, 3}")
	a.poll("the new constant", func() bool { return a.next()["limit"] == "3" })
	a.moves("main.c", "enter=%d", "Enter=%d")
	a.poll("the new loop", func() bool { return a.next()["Enter"] == "1" })
	a.want(a.next(), "limit", "3", "pid", before["pid"])
	a.ticks()
}

// The loop's variables have to stay where they are, and the constant changes
// before and after that.
func TestLoopConstGrows(t *testing.T) {
	t.Parallel()
	a := startLevels(t, false, "held[1]", "limits[1]", "\tconst int *held = limits;\n", "", "\tint tick = 0;\n", "", "\t\ttick++;\n", "",
		"for (;;)", "for (int tick = 1; tick < 1000000; tick++)")
	before := a.next()
	a.moves("level.c", "limits[2] = {1, 2}", "limits[2] = {1, 3}")
	a.poll("the new constant", func() bool { return a.next()["limit"] == "3" })
	last := a.next().num("tick")
	enter := "enter"
	if a.shifts("main.c", "usleep(3000);", "int more[40] = {tick};\n\t\tusleep(3000 + more[1]);", "enter=%d", "Enter=%d") {
		enter = "Enter"
	}
	a.poll("the loop", func() bool { return a.next()[enter] == "1" })
	if now := a.next().num("tick"); now < last || now > last+10000 {
		t.Errorf("tick is %d after %d", now, last)
	}
	a.want(a.next(), "limit", "3", "pid", before["pid"])
	a.moves("level.c", "limits[2] = {1, 3}", "limits[2] = {1, 4}")
	a.poll("the next constant", func() bool { return a.next()["limit"] == "4" })
	a.want(a.next(), enter, "1", "pid", before["pid"])
	a.ticks()
}

// After a restart gave main the constant's new place, nothing knows its
// variables, as its file was never saved: the next edit needs a restart too.
func TestLoopConstAlong(t *testing.T) {
	t.Parallel()
	a := startLevels(t, true, "held[1]", "limits[1]", "\tconst int *held = limits;\n", "", "\tint tick = 0;\n", "", "\t\ttick++;\n", "",
		"for (;;)", "for (int tick = 1; tick < 1000000; tick++)")
	after := a.takenAlong(a.next(), "level.c", "#include \"level.h\"", "#define limits others\n#include \"level.h\"\n#undef limits",
		"const int limits[2] = {1, 2}", "const unsigned limits[9] = {1, 3}")
	a.want(after, "limit", "3")
	after = a.takenAlong(after, "main.c", "usleep(3000);", "int more[40] = {tick};\n\t\tusleep(3000 + more[1]);")
	a.want(after, "limit", "3")
	a.moves("main.c", "enter=%d", "Enter=%d")
	a.poll("the new loop", func() bool { return a.next()["Enter"] == "1" })
	a.want(a.next(), "limit", "3", "pid", after["pid"])
}

func TestConstAlong(t *testing.T) {
	t.Parallel()
	a := startLevels(t, true)
	before := a.next()
	a.patched(a.edit("level.c", "{20, two}", "{21, two}"), "enter", "size")
	a.want(a.next(), "size", "21", "pid", before["pid"])
	after := a.takenAlong(before, "level.c", "limits[2] = {1, 2}", "limits[2] = {1, 3}")
	a.want(after, "limit", "3", "size", "21", "enter", "1")
	a.patched(a.edit("level.c", "{10, one}", "{10, two}"), "enter", "size")
	a.want(a.next(), "limit", "3", "size", "21", "enter", "2", "pid", after["pid"])
	after = a.takenAlong(after, "main.c", "int main(void)", "int main(int argc, char **argv)", "held[1]", "held[argc]")
	a.waitLog("the parameters or the result of main changed, and nothing calls it again")
	a.want(after, "limit", "3", "size", "21", "enter", "2")
}

// The fix of a crash is in a constant, to which the registers of the crash
// still point.
func TestCrashConst(t *testing.T) {
	t.Parallel()
	a := startLevels(t, false)
	before := a.next()
	for range 2 {
		a.matches(a.saves("It waits", "level.c", "{10, one}", "{10, 0}"), `in enter at main\.c`)
		a.matches(a.saves("the program goes on", "level.c", "{10, 0}", "{10, one}"), `enter runs again`)
		a.want(a.next(), "enter", "1", "pid", before["pid"])
		a.patched(a.edit("level.c", "{20, two}", "{22, two}"), "enter", "size")
		a.patched(a.edit("level.c", "{22, two}", "{20, two}"), "enter", "size")
	}
	a.ticks()
}
