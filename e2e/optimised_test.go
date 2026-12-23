package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOptimisedBuild(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.waitLog("! the program is built with -O2")
	a.waitLog("Build with -O0 instead")
	first := a.next()
	const again = "! main.cpp is built with -O2, so the program may still use old code"
	if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, again) {
		t.Errorf("no warning: %s", said)
	}

	// A debug build from here on.
	for _, f := range []string{"build.sh", "compile_commands.json"} {
		p := filepath.Join(a.dir, f)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.ReplaceAll(string(b), "-O2", "-O0")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	objs, _ := filepath.Glob(filepath.Join(a.dir, "*.o"))
	for _, o := range objs {
		os.Remove(o)
	}
	from := len(a.snapshot(&a.log))
	a.want(a.restarted(first, "app.h", "int a, b;", "int a, b, c;"), "label", "v2")
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "label", "v3")
	for _, l := range a.snapshot(&a.log)[from:] {
		if strings.HasPrefix(l, "hotcraft !") {
			t.Errorf("a warning about a debug build: %s", l)
		}
	}
}

func TestPartlyOptimisedBuild(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(name string) []string {
		if name == "other.cpp" {
			return []string{"-g", "-O2"}
		}
		return []string{"-g", "-O0"}
	})

	// A test next to the program, which has the same headers.
	stray := filepath.Join(a.dir, "stray.cpp")
	if err := os.WriteFile(stray, []byte("#include \"app.h\"\nint stray() { return scale(1); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(a.dir, "compile_commands.json")
	b, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	entries = append(entries, map[string]any{"directory": a.dir, "file": stray, "arguments": []string{env("CXX", "c++"), "-std=c++17", "-O3", "-c", "stray.cpp"}})
	b, _ = json.Marshal(entries)
	if err := os.WriteFile(db, b, 0o644); err != nil {
		t.Fatal(err)
	}
	a.sh(env("CXX", "c++"), "-g", "-o", "app", "-pthread", "hot.cpp.o", "main.cpp.o", "other.cpp.o", "util.c.o") // newer than stray.cpp

	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.waitLog("! other.cpp is built with -O2")
	said := a.edit("main.cpp", `"v1"`, `"v2"`)
	a.patched(said, "label()")
	if strings.Contains(said, "hotcraft !") {
		t.Errorf("a warning about a file that isn't optimised: %s", said)
	}
	a.want(a.next(), "label", "v2")
	if said := a.edit("other.cpp", "side * side", "side + 50"); !strings.Contains(said, "! other.cpp is built with -O2") {
		t.Errorf("no warning: %s", said)
	}
}

// On macOS, the debug information says which file a static variable is from.
// Without it, a patch must not start the variable again.
func TestNoDebugInformation(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(string) []string { return []string{"-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"})
	first := a.next()
	if runtime.GOOS != "darwin" {
		a.patched(a.edit("other.cpp", "counter += 1;", "counter += 2;"), "other_bump()")
		if now := a.next(); now.num("other") <= first.num("other") {
			t.Errorf("other began again: %v", now)
		}
		if said := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(said, "hotcraft !") {
			t.Errorf("a warning without a reason: %s", said)
		}
		return
	}
	a.waitLog("! the static functions and variables of ")
	a.waitLog("Build with -g, and without -flto")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()") // needs none of them
	second := a.restarted(first, "other.cpp", "counter += 1;", "counter += 2;")
	a.waitLog("the variable counter can't be found in the program")
	if got, want := second.num("other"), 500+2*second.num("tick"); got != want {
		t.Errorf("other=%d, want %d", got, want)
	}
	from := len(a.snapshot(&a.log))
	a.restarted(second, "main.cpp", "static void worker() {", "static void worker() {\n\ttotal += 0 * counter;")
	a.waitLogFrom(from, "the program has no copy of worker() that can be replaced")
}
