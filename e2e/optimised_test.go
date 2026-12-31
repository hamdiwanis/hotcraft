package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestOptimisedBuild(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.waitLog("! the program is built with -O2")
	a.waitLog("More saves work if you build with -O0")
	first := a.restarted(a.next(), "main.cpp", `"v1"`, `"v2"`) // main has a copy of label
	a.waitLog("the change is also in main(), which is running")
	a.want(first, "label", "v2")

	// A debug build from here on.
	objs, _ := filepath.Glob(filepath.Join(a.dir, "*.o"))
	for _, o := range objs {
		os.Remove(o)
	}
	from := len(a.snapshot(&a.log))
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
	a.waitLogFrom(from, "the compiler options of 4 files changed")
	a.waitLogFrom(from, "● restarted")
	first = a.next()
	a.want(first, "label", "v2")
	a.want(a.restarted(first, "app.h", "int a, b;", "int a, b, c;"), "label", "v2")
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "label", "v3")
	for _, l := range a.snapshot(&a.log)[from:] {
		if strings.HasPrefix(l, "hcc !") {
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
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "hcc !") {
		t.Errorf("a warning about a file that isn't optimised: %s", said)
	}
	a.want(a.next(), "label", "v2")
	a.patched(a.edit("other.cpp", "side * side", "side + 50"), "Square::area() const")
	a.want(a.next(), "area", "53")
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
		if said := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(said, "hcc !") {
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

// hcc learns what the compiler did from its own compile. If the program was
// built in another way, that says nothing.
func TestOtherOptions(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2"} })
	a.sh(env("CXX", "c++"), "-std=c++17", "-g", "-Os", "-c", "work.cpp", "-o", "work.cpp.o")
	a.sh(env("CXX", "c++"), "-o", "app", "-pthread", "main.cpp.o", "more.cpp.o", "work.cpp.o")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	said := a.edit("work.cpp", "return w * h;", "return w * h + 1;")
	if !strings.Contains(said, "↻") || !strings.Contains(said, "isn't what the command for work.cpp in compile_commands.json gives") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "area", "20")
	a.patched(a.edit("more.cpp", "return 1;", "return 100;"), "one()") // built as expected
	a.want(a.next(), "small", "100/0")
}

func TestOptimisedNewFile(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	first := a.next()
	a.write("new.cpp", `#include "work.h"
static int calls = 0;
int from_new_file(int x) {
	auto twice = [](int y) { return y * 2; };
	return ++calls * 1000 + twice(clamp(x));
}
`)
	said := a.edit("work.cpp", "int uses_range(int x) { return range(x) > 3 ? 1000 : 1; }", "int from_new_file(int x);\nint uses_range(int x) { return from_new_file(x); }")
	a.patched(said, "uses_range(int)", "*")
	contains(t, said, "new.cpp is new in the program, compiled like ")
	a.counts("range", 12)
	a.patched(a.edit("new.cpp", "y * 2", "y * 3"), "from_new_file(int)", "*")
	a.counts("range", 18)
	const lambda = "	return [base](int x) { return base + x; };"
	a.refused(a.edit("work.cpp", lambda, "	std::function<int(int)> other = [](int y) { return y + 1; };\n	if (other(base) < 0) return other;\n"+lambda), "the captures of a lambda changed: ", "callback")
	a.edit("work.cpp", "	std::function<int(int)> other = [](int y) { return y + 1; };\n	if (other(base) < 0) return other;\n", "")

	a.rewrite("new.cpp", "static int calls", "int same_b(int x) { return x * 31 + 7; }\nstatic int calls")
	a.refused(a.edit("more.cpp", "int same_b(int x) { return x * 31 + 7; }\n", ""), "same_b(int) is in new.cpp now, and more.cpp is optimised")
	a.want(a.counts("range", 18), "same", first["same"], "pid", first["pid"])
	a.rewrite("new.cpp", "int same_b(int x) { return x * 31 + 7; }\n", "")
	a.edit("more.cpp", "int other_percent", "int same_b(int x) { return x * 31 + 7; }\n\nint other_percent")

	a.switched("deoptimize", "new.cpp")
	a.counts("range", 18)
	a.patched(a.edit("new.cpp", "twice(clamp(x))", "twice(clamp(x)) + 1"), "from_new_file(int)")
	a.counts("range", 19)
	a.switched("optimize", "new.cpp")
	a.counts("range", 19)

	a.switched("deoptimize", "new.cpp")
	a.patched(a.edit("new.cpp", "	auto twice", "	auto once = [](int y) { return y + 1; };\n	auto twice", "twice(clamp(x))", "twice(once(clamp(x)))"), "from_new_file(int)", "*")
	a.counts("range", 22)
	a.notSwitched("optimize", "new.cpp", "a lambda was added, removed or moved since new.cpp runs without optimisation")
	a.want(a.counts("range", 22), "pid", first["pid"])
}

func TestLinkTimeOptimisation(t *testing.T) {
	t.Parallel()
	if strings.Contains(env("CXX", "c++"), "clang") && runtime.GOOS != "darwin" {
		t.Skip("clang needs a linker plugin for this")
	}
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-flto"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	said := a.edit("work.cpp", "return w * h;", "return w * h + 1;")
	if !strings.Contains(said, "↻") || !strings.Contains(said, "work.cpp is built with -flto") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "area", "20")
}

// A file that hcc can't compile may have copies of code from a header.
func TestUnknownFile(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2"} })
	a.unlist("more.cpp")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	said := a.edit("work.h", "clamp(x) * 1", "clamp(x) * 2")
	if !strings.Contains(said, "more.cpp has its own copy of code from work.h, and isn't in compile_commands.json") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "percent", "50/50")

	// The header comes along with the save that ends a mistake.
	contains(t, a.edit("work.h", "clamp(x) * 2", "clamp(x) * 1"), "no function changed")
	contains(t, a.edit("work.cpp", "return w * h;", "return w * h"), "compile error")
	contains(t, a.edit("work.h", "clamp(x) * 1", "clamp(x) * 2"), "compile error")
	a.refused(a.edit("work.cpp", "return w * h", "return w * h;"), "more.cpp has its own copy of code from work.h")
	a.want(a.next(), "percent", "50/50")
}

func TestUnknownLibrary(t *testing.T) {
	t.Parallel()
	a := buildHeroes(t)
	a.unlist("tools.cpp")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	said := a.edit("shared.h", "return h->power();", "return h->power() * 2;")
	if !strings.Contains(said, "tools.cpp has its own copy of code from shared.h, and isn't in compile_commands.json") {
		t.Errorf("not refused: %s", said)
	}
	if st := a.next(); !strings.HasSuffix(st["app"], ",5") || !strings.HasSuffix(st["tools"], ",5") {
		t.Errorf("something changed: %v", st)
	}
}

// unlist takes a file out of compile_commands.json.
func (a *app) unlist(name string) {
	a.t.Helper()
	db := filepath.Join(a.dir, "compile_commands.json")
	b, err := os.ReadFile(db)
	if err != nil {
		a.t.Fatal(err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(b, &entries); err != nil {
		a.t.Fatal(err)
	}
	b, _ = json.Marshal(slices.DeleteFunc(entries, func(e map[string]any) bool { return e["file"] == filepath.Join(a.dir, name) }))
	if err := os.WriteFile(db, b, 0o644); err != nil {
		a.t.Fatal(err)
	}
}

// Some linkers keep one copy of functions with the same code.
func TestFolded(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-ffunction-sections"} })
	folded := false
	for _, ld := range []string{"gold", "lld"} {
		cmd := exec.Command(env("CXX", "c++"), "-fuse-ld="+ld, "-Wl,--icf=all", "-o", "app", "-pthread", "main.cpp.o", "more.cpp.o", "work.cpp.o")
		cmd.Dir = a.dir
		if _, err := cmd.CombinedOutput(); err == nil {
			folded = true
			break
		}
	}
	if !folded {
		missing(t, "a linker that folds functions")
	}
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	said := a.edit("more.cpp", "same_a(int x) { return x * 31 + 7", "same_a(int x) { return x * 31 + 8")
	if now := a.next(); strings.Contains(said, "✓") != (now["same"] == "70/69") || now["same"] == "70/70" {
		t.Errorf("%s\n%v", said, now)
	}
}

// Old code can wait on a stack that no thread uses for now.
func TestOwnStacks(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2"} })
	const fiber = `
#include <ucontext.h>
static ucontext_t main_context, fiber;
static char stack[65536];
static void run() { swapcontext(&fiber, &main_context); }
__attribute__((constructor)) static void start() {
	getcontext(&fiber);
	fiber.uc_stack.ss_sp = stack;
	fiber.uc_stack.ss_size = sizeof stack;
	makecontext(&fiber, run, 0);
	swapcontext(&main_context, &fiber);
}
`
	if err := os.WriteFile(filepath.Join(a.dir, "fiber.cpp"), []byte(fiber), 0o644); err != nil {
		t.Fatal(err)
	}
	a.sh(env("CXX", "c++"), "-Wno-deprecated-declarations", "-D_XOPEN_SOURCE", "-g", "-o", "app", "-pthread", "main.cpp.o", "more.cpp.o", "work.cpp.o", "fiber.cpp")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.patched(a.edit("work.cpp", "mean=%.2f", "mean=%.1f"), "work(int)")
	said := a.edit("work.cpp", both...)
	if !strings.Contains(said, "↻") || !strings.Contains(said, "the program has stacks of its own (") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "keeps", "43214", "mean", "1.5", "wrong", "0")
}
