package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func (a *app) builtAndDestroyed() []string {
	a.t.Helper()
	b, err := os.ReadFile(filepath.Join(a.dir, "app.notes"))
	if err != nil && !os.IsNotExist(err) {
		a.t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestNewGlobals(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "globals")
	pid := a.next()["pid"]
	value := func(from, to string, globals ...string) string {
		t.Helper()
		pairs := []string{"value() { " + from + " }", "value() { " + to + " }"}
		if len(globals) > 0 {
			pairs = append(pairs, "// GLOBALS", strings.Join(globals, "\n")+"\n// GLOBALS")
		}
		return a.edit("main.cpp", pairs...)
	}
	said := value("return 0;", "return fresh.n;", `static Track fresh("fresh", triple(14));`)
	a.patched(said, "value()")
	if !strings.Contains(said, "set up the new fresh") {
		t.Errorf("no word about the new global: %s", said)
	}
	a.want(a.next(), "value", "42", "pid", pid)
	a.patched(value("return fresh.n;", "return ++fresh.n;"), "value()")
	if v := a.next().num("value"); v < 43 {
		t.Errorf("value=%d: the global lost its value", v)
	}

	// Several that need each other, and one that nothing uses yet.
	a.patched(value("return ++fresh.n;", "return (int)joined.size() * 100 + limit * 10 + *owned;",
		`namespace { std::vector<int> sizes{1, 2, 3}; }`,
		`static std::map<int, std::string> named{{3, "three"}};`,
		`std::string joined = named.at((int)sizes.size()) + "!";`,
		`static const int limit = nested(2);`,
		`static int least = nested(2);`,
		`static int *owned = new int(least + 1);`,
		`static Track unused[2] = {{"unused", 1}, {"unused", 2}};`), "value()")
	a.want(a.next(), "value", "667", "pid", pid)

	// Gone and back: it's still the same object.
	a.edit("main.cpp", `static Track unused[2] = {{"unused", 1}, {"unused", 2}};`, "// UNUSED")
	said = a.edit("main.cpp", "// UNUSED", `static Track unused[2] = {{"unused", 1}, {"unused", 2}};`)
	if strings.Contains(said, "set up") {
		t.Errorf("set up once more: %s", said)
	}

	// Two files get one inline variable, and the functions that use it.
	h := filepath.Join(a.dir, "track.h")
	b, err := os.ReadFile(h)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, a.hears(func() {
		a.save(h, strings.Replace(string(b), "// HEADER", "inline Track both(\"both\", 5);\ntemplate <class T> Track Holder<T>::track(\"held\", 6);\n// HEADER", 1))
	}), "set up the new both")
	a.patched(value("return (int)joined.size() * 100 + limit * 10 + *owned;", "return ++both.n + Holder<int>::track.n;"), "value()")
	a.patched(a.edit("other.cpp", "return (int)names.size();", "return both.n;"), "from_other()")
	if st := a.next(); st.num("other") < 6 || st["pid"] != pid {
		t.Errorf("other=%s: each file has a variable of its own", st["other"])
	}

	if err := os.WriteFile(filepath.Join(a.dir, "app.quit"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-a.done; err != nil {
		t.Errorf("the program ended with %v", err)
	}
	a.done <- nil
	want := []string{"built fresh", "built unused", "built unused", "built both", "built held",
		"destroyed held", "destroyed both", "destroyed unused", "destroyed unused", "destroyed fresh", "destroyed second", "destroyed first"}
	if got := a.builtAndDestroyed(); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A new global may use variables of the program that nothing changes.
func TestGlobalsFromSettled(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": `#include <cstdio>
#include <string>
#include <unistd.h>
#include <vector>
static int width = 3;
static int sizes[] = {1, 2};
static const char *root = "/data";
static int used = 1;
static int value() { return 0; }
static std::string text() { return std::string(root) + std::to_string(width + sizes[0]); }
int main() {
	for (int tick = 1;; tick++) {
		used++;
		std::printf("tick=%d pid=%d value=%d text=%s used=%d\n", tick, (int)getpid(), value(), text().c_str(), used > 0);
		std::fflush(stdout);
		usleep(20000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	pid := a.next()["pid"]
	a.patched(a.edit("main.cpp", "static int value() { return 0; }", `static std::vector<int> cells(width, 7);
static std::string path = std::string(root) + "/x";
static int total = cells[2] + sizes[1];
static int value() { return (int)(cells.size() * 100 + path.size() * 10) + total; }`), "value()", "*") // clang may put functions of std::string in another order
	a.want(a.next(), "value", "379", "pid", pid)
	contains(t, a.edit("main.cpp", "width = 3", "width = 4"), "✓ width has its new initial value now")
	a.want(a.next(), "value", "379", "text", "/data5", "pid", pid)
	a.refused(a.edit("main.cpp", "static int value()", "static std::vector<int> more(used);\nstatic int value()"), "it uses used, which the program may be using too")
}

func TestRefusedGlobals(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "globals")
	before := a.next()
	for _, c := range []struct{ old, new, why string }{
		{`first("first", counted())`, `first("1st", counted())`, "runs at startup changed"},
		{"static int calls = 0;", "int triple(int n);\nstatic int calls = triple(0);", "runs at startup changed"},
		{"// GLOBALS", `static Track fresh("fresh", counted());`, "it uses calls, which the program may be using too"},
		{"// GLOBALS", `static Track fresh(second.name, 1);`, "it uses second, which the program may be using too"},
		{"// GLOBALS", `__attribute__((constructor)) static void early() {}`, "a function that runs at startup was added: early()"},
		{"// GLOBALS", `__attribute__((destructor)) static void late() {}`, "a function that runs at exit was added: late()"},
		{"int triple(int n) { return n * 3; }", "int triple(int n) { return n * 4; }\nint nested(int n);\nstatic Track fresh(\"fresh\", nested(2));", "it uses triple(int), which changed too"},
	} {
		a.refused(a.edit("main.cpp", c.old, c.new), c.why)
		if said := a.edit("main.cpp", c.new, c.old); !strings.Contains(said, "no function changed") {
			t.Errorf("after %s: %s", c.new, said)
		}
	}
	if got := a.builtAndDestroyed(); !slices.Equal(got, []string{""}) {
		t.Errorf("a refused global was set up: %q", got)
	}
	a.patched(a.edit("main.cpp", "int triple(int n) { return n * 3; }", "int triple(int n) { return n * 4; }\nstatic Track fresh(\"fresh\", triple(2));", "value() { return 0; }", "value() { return fresh.n; }"), "value()", "triple(int)")
	a.want(a.next(), "value", "8", "pid", before["pid"])
}

// startSlow starts a program where hotcraft waits 3 seconds for new globals.
func startSlow(t *testing.T) *app {
	t.Helper()
	a := build(t, "globals")
	a.env = append(a.env, "HOTCRAFT_SETUP=3s")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	return a
}

func TestSlowGlobal(t *testing.T) {
	t.Parallel()
	a := startSlow(t)
	pid := a.next()["pid"]
	p := filepath.Join(a.dir, "main.cpp")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, a.hears(func() {
		a.save(p, strings.NewReplacer("// GLOBALS", "static Track slow(\"slow\", (sleep(5), 42));\nusing Function = int (*)();\nstatic Function held = (getpid(), +[] { return 7; });", "value() { return 0; }", "value() { return slow.n + held(); }").Replace(string(b)))
	}), "setting up the new global slow, held takes too long")
	a.want(a.next(), "value", "0", "pid", pid)
	a.patched(a.edit("main.cpp", "static Track slow", "static int early = [] { return getpid() ? 2 : 0; }();\nstatic Track slow", "return slow.n + held();", "return slow.n + held() + early;"), "value()", "*")
	a.want(a.next(), "value", "51", "pid", pid)
	if got := a.builtAndDestroyed(); !slices.Equal(got, []string{"built slow"}) {
		t.Errorf("set up more than once: %q", got)
	}
}

func TestThrowingGlobal(t *testing.T) {
	t.Parallel()
	for name, arg := range map[string]string{"throws": `std::stoi("none")`, "crashes": "*(volatile int *)8"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := startBuild(t, "globals")
			bad := `static Track bad("bad", ` + arg + ");"
			a.edit("main.cpp", "// GLOBALS", bad)
			a.waitLog("the program ended while the new global bad was set up")
			a.waitLog("the program crashed (")
			a.edit("main.cpp", bad, "// GLOBALS", "value() { return 0; }", "value() { return 5; }")
			a.want(a.next(), "value", "5")
		})
	}
}

// TestGlobalInFrame checks which thread sets up a new global.
func TestGlobalInFrame(t *testing.T) {
	t.Parallel()
	for option, want := range map[string]string{"-DFRAMES": "3", "-DNO_FRAMES": "4"} {
		a := startFrames(t, option)
		a.patched(a.edit("main.cpp", "// EXTRA", "static pthread_t setter = pthread_self();",
			"torn, forked, trace", "torn, pthread_equal(setter, looper) ? 3 : 4, trace"), "round(int)")
		a.want(a.next(), "forked", want, "torn", "0")
	}
}
