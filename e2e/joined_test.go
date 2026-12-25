package e2e

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func buildOptimised(t *testing.T) *app {
	t.Helper()
	return buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
}

// A restart without a build brings optimised code along, and the saves after it
// find that.
func TestOptimisedAlong(t *testing.T) {
	t.Parallel()
	a := buildOptimised(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	first := a.next()
	same := func(but ...string) state {
		t.Helper()
		now := a.next()
		for k, v := range first {
			if k != "tick" && k != "counter" && k != "seen" && k != "pid" && !slices.Contains(but, k) && now[k] != v {
				t.Errorf("%s is %s, and was %s", k, now[k], v)
			}
		}
		a.want(now, append(but, "counter", now["tick"])...)
		return now
	}
	edit := func(old, new string) {
		t.Helper()
		a.patched(a.edit("work.cpp", "x * by + "+old, "x * by + "+new), "scaled(int, int)", "*")
	}
	edit("(x ^ by) % 3", "(x ^ by) % 3 + 1000")
	a.restart()
	if now := same("scaled", "2035"); now["pid"] == first["pid"] {
		t.Error("still the old process")
	}
	edit("(x ^ by) % 3 + 1000", "(x ^ by) % 3 + 2000")
	same("scaled", "4035")
	edit("(x ^ by) % 3 + 2000", "(x ^ by) % 3")
	same("scaled", "35")

	a.switched("deoptimize", "work.cpp")
	edit("(x ^ by) % 3", "(x ^ by) % 3 + 3000")
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, `work.cpp runs without optimisation; "hcc optimize work.cpp" ends that`) {
		t.Errorf("hcc restart: %v %s", err, out)
	}
	same("scaled", "6035", "how", "plain/plain")
	a.switched("optimize", "work.cpp")
	a.restart()
	same("scaled", "6035")
	a.switched("deoptimize", "work.cpp")
	same("scaled", "6035", "how", "plain/plain")
}

// Nobody knows what an optimised call would leave behind.
func TestCrashOptimised(t *testing.T) {
	t.Parallel()
	a := buildOptimised(t)
	a.startBuild()
	first := a.next()
	said := a.saves("The next save starts it again", "work.cpp", "x * by + (x ^ by) % 3", null+" return x * by + (x ^ by) % 3")
	a.matches(said, `segmentation fault`, `It can't go on: .* is optimised, so hcc can't tell what it would leave behind`)
	from := len(a.snapshot(&a.log))
	a.edit("work.cpp", null+" return x * by", "x * by")
	a.waitLogFrom(from, "● restarted")
	if now := a.next(); now["pid"] == first["pid"] || now["scaled"] != first["scaled"] {
		t.Errorf("after the fix: %v", now)
	}
}

func TestCrashLibrary(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	before := a.loads(true)
	for _, c := range []struct{ file, old, crash, name string }{
		{"engine.cpp", "return scale(7);", null + " return scale(7);", "engine_scaled"},
		{"plugin.cpp", "return part.size;", null + " return part.size;", "plugin_part"},
		{"shared.h", "return x * 1;", "return x == 7 ? *(volatile int *)8 : x * 1;", "scale"},
	} {
		a.matches(a.saves("It waits", c.file, c.old, c.crash), `segmentation fault\) in `+c.name+`(\(.*\))? at `+c.file)
		a.matches(a.saves("the program goes on", c.file, c.crash, c.old), c.name+`(\(.*\))? runs again`)
		a.want(a.next(), "pid", before["pid"], "scaled", "7/7", "part", "4")
	}
	a.ticks()
}

// The running loop of a function in a library goes on in its new code.
func TestLoopLibrary(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.rewrite("engine.cpp", "#include <stdexcept>\n", "#include <stdexcept>\n#include <unistd.h>\n\nint spins;\n\nvoid engine_spin() {\n\tfor (;;) {\n\t\tspins = 1;\n\t\tusleep(1000);\n\t}\n}\n")
	a.rewrite("main.cpp", "int extra() { return 0; }", "extern int spins;\nvoid engine_spin();\nint extra() { return spins; }")
	a.rewrite("main.cpp", "\tint pressed = 0;", "\tstd::thread(engine_spin).detach();\n\tint pressed = 0;")
	a.sh("sh", "build.sh")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.see("extra", "1")
	for _, n := range []string{"2", "3", "1", "4"} {
		a.patched(a.edit("engine.cpp", "spins = "+a.next()["extra"], "spins = "+n), "engine_spin()")
		a.want(a.see("extra", n), "pid", first["pid"])
	}
	a.ticks()
}

// A library is loaded while one of its sources has a mistake.
func TestLibraryMistake(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 +")
	from := len(a.snapshot(&a.log))
	a.want(a.loads(true), "plugin", "9011")
	a.waitLogFrom(from, "a library was loaded without the latest changes")
	a.waitLogFrom(from, "plugin.cpp")
	a.patched(a.edit("plugin.cpp", "counter * 10 +;", "counter * 10 + 2;"), "plugin_tick")
	if st := a.next(); st.num("plugin")%10 != 2 {
		t.Errorf("the plugin has its old code: %v", st)
	}
}
