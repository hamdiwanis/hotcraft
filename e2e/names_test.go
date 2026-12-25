package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const calc = `static int calls;
static int step(int n) { return n + 1; }
int NAME(void) { return step(calls++ * 0) * 10 + (calls > 1); }
`

var names = map[string]string{
	"one/calc.c":   strings.Replace(calc, "NAME", "one", 1),
	"two/calc.c":   strings.Replace(calc, "NAME", "two", 1),
	"two.c":        "int two(void) { return 2; }\n",
	"three/calc.c": strings.Replace(calc, "NAME", "one", 1) + "int three(void) { return 3; }\n",
	"variant.c": `#ifdef TOOL
int variant(void) { return 100; }
int main(void) { return variant(); }
#else
static int calls;
int variant(void) { return 5 + calls++ * 0; }
#endif
`,
	"main.c": `#include <stdio.h>
#include <unistd.h>
int one(void);
int two(void);
int variant(void);
const char *label(void) { return "v1"; }
int main(void) {
  for (int n = 1;; n++) {
    printf("n=%d one=%d two=%d variant=%d label=%s\n", n, one(), two(), variant(), label());
    fflush(stdout);
    usleep(20000);
  }
}
`,
}

// buildNames builds a project with two programs. The one that runs has the first sources.
func buildNames(t *testing.T, debug string, first ...string) *app {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	var db []map[string]any
	var objs []string
	compile := func(name, out string, more ...string) {
		args := append([]string{env("CC", "cc"), debug, "-O0", "-c", name, "-o", out}, more...)
		a.sh(args...)
		db = append(db, map[string]any{"directory": dir, "file": name, "arguments": args})
	}
	for name, src := range names {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	compile("variant.c", "tool.o", "-DTOOL")
	compile("variant.c", "same.o", "-DUNUSED")
	for _, name := range append(first, "variant.c") {
		objs = append(objs, strings.ReplaceAll(name, "/", "-")+".o")
		compile(name, objs[len(objs)-1])
	}
	for name := range names {
		if !slices.Contains(first, name) && name != "variant.c" {
			compile(name, strings.ReplaceAll(name, "/", "-")+".o")
		}
	}
	a.sh(append([]string{env("CC", "cc"), "-g", "-o", "app"}, objs...)...)
	b, _ := json.Marshal(db)
	if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSameNames(t *testing.T) {
	t.Parallel()
	a := buildNames(t, "-g", "one/calc.c", "main.c", "two/calc.c")
	a.start("", nil)
	a.want(a.next(), "one", "11", "two", "11", "variant", "5")
	a.patched(a.edit("two/calc.c", "n + 1", "n + 2"), "step")
	a.want(a.next(), "one", "11", "two", "21")
	a.patched(a.edit("one/calc.c", "n + 1", "n + 3"), "step")
	a.want(a.next(), "one", "31", "two", "21")
	a.patched(a.edit("variant.c", "return 5", "return 6"), "variant")
	a.want(a.next(), "variant", "6")

	if said := a.edit("three/calc.c", "n + 1", "n + 4"); !strings.Contains(said, "calc.c: not part of this program") {
		t.Errorf("hotcraft said %q about a file of another program", said)
	}
	a.want(a.next(), "one", "31", "two", "21")
}

func TestSameNamesWithoutDebug(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("there, statics can't be found at all without -g")
	}
	t.Parallel()
	a := buildNames(t, "-g0", "one/calc.c", "main.c", "two/calc.c")
	a.start("", nil)
	a.patched(a.edit("main.c", `"v1"`, `"v2"`), "label")
	a.want(a.next(), "label", "v2")
	a.patched(a.edit("variant.c", "return 5", "return 6"), "variant")
	a.want(a.next(), "variant", "6")
	said := a.edit("two/calc.c", "n + 1", "n + 2")
	if !strings.Contains(said, "not patched") || !strings.Contains(strings.Join(a.snapshot(&a.log), "\n"), "2 source files called calc.c, and hcc can't tell them apart") {
		t.Errorf("hotcraft said %q about one of two files that look the same", said)
	}
	a.want(a.next(), "one", "11", "two", "11")
	if said := a.edit("two/calc.c", "n + 2", "n + 1"); strings.Contains(said, "nothing in the program uses") {
		t.Errorf("hotcraft said %q about a file that may be in the program", said)
	}

	b := buildNames(t, "-g0", "one/calc.c", "main.c", "two.c")
	b.start("", nil)
	b.patched(b.edit("one/calc.c", "n + 1", "n + 3"), "step")
	b.want(b.next(), "one", "31", "two", "2")
	if said := b.edit("two/calc.c", "n + 1", "n + 4"); !strings.Contains(said, "calc.c: not part of this program") {
		t.Errorf("hotcraft said %q about a file of another program", said)
	}
	b.want(b.next(), "one", "31", "two", "2")
}
