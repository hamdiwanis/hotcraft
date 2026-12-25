package e2e

import (
	"os"
	"runtime"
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

// restartAlong starts the program again, which must not build.
func (a *app) restartAlong(was state) state {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	a.restart()
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "building") {
		a.t.Fatalf("there was a build: %s", said)
	}
	now := a.next()
	if was["pid"] != "" && now["pid"] == was["pid"] {
		a.t.Errorf("still the old process: %v", now)
	}
	return now
}

// What a save added goes into a restarted program too, and later saves find it
// there.
func TestGlobalAlong(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "globals")
	first := a.next()
	a.patched(a.edit("main.cpp", "// GLOBALS", "static Track fresh(\"fresh\", triple(14));\n// GLOBALS", "value() { return 0; }", "value() { return fresh.n; }"), "value()")
	now := a.restartAlong(first)
	a.want(now, "value", "42", "text", first["text"], "primes", first["primes"])
	a.patched(a.edit("main.cpp", "return fresh.n;", "return ++fresh.n;"), "value()")
	a.patched(a.edit("main.cpp", "// GLOBALS", "static Track second_one(\"second one\", triple(100));\n// GLOBALS", "return ++fresh.n;", "return ++fresh.n + second_one.n;"), "value()")
	if st := a.next(); st.num("value") < 343 || st["pid"] != now["pid"] {
		t.Errorf("%v", st)
	}
	st := a.restartAlong(now)
	a.want(st, "value", itoa(342+st.num("tick")))
}

func TestThreadLocalAlong(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("new thread-locals need a build")
	}
	t.Parallel()
	a := startBuild(t, "threadlocals")
	first := a.next()
	const body = "if (!who) who = id + 1; return base + who;"
	a.patched(a.edit("main.cpp", "work(int id) { return id; }", "work(int id) { "+body+" }", "// GLOBALS", "static thread_local int who;\nthread_local long base = 500;\n// GLOBALS"), "work(int)")
	now := a.restartAlong(first)
	a.want(now, "a", "501", "b", "502", "c", "503")
	a.patched(a.edit("main.cpp", body, "if (id < 2) base += 1000; return base + who;"), "work(int)")
	a.next()
	if st := a.next(); st.num("a")%1000 != 501 || st.num("a") < 1501 || st["pid"] != now["pid"] {
		t.Errorf("%v", st)
	}
	a.patched(a.edit("main.cpp", "// GLOBALS", "static thread_local long more = 20000;\n// GLOBALS", "return base + who;", "return more + who;"), "work(int)")
	a.next()
	a.want(a.next(), "a", "20001", "b", "20002", "pid", now["pid"])
}

func TestClosuresAlong(t *testing.T) {
	t.Parallel()
	c := newClosures(startBuild(t, "closures"))
	first := c.next()
	const one = "\t*to++ = [a](int x) { return x + a + 7001; };\n"
	c.save("one before", one, "\t*to++ = [a](int x) { return x - a * 2 + 7005; };\n"+one)
	c.save("one less", "\t*to++ = [a](int x) { return x * a + 7002; };\n", "")
	c.restartAlong(first)
	n := &closures{app: c.app, version: c.version, now: map[int]int{}}
	n.live()
	n.check("after the restart")
	n.save("one more", one, one+"\t*to++ = [a](int x) { return x - a * 3 + 7006; };\n")
	n.save("a change", "x - a * 2 + 7005", "x - a * 4 + 7105")
}

// The build still has the function in its first file.
func TestMovedAlong(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "files")
	first := a.next()
	a.patched(a.both(map[string]string{"main.cpp": a.read("main.cpp", step, ""), "other.cpp": a.read("other.cpp") + stepElse}), "step(int)", "*")
	a.restartAlong(first)
	a.stepped()
	a.patched(a.edit("other.cpp", "calls + 1000000", "calls + 2000000"), "step(int)")
	if st := a.next(); st.num("calls") != 2000000+st.num("tick") {
		t.Errorf("not the new code, or the variable lost its value: %v", st)
	}
}

// A lambda that got another number crashes, and goes on.
func TestCrashClosure(t *testing.T) {
	t.Parallel()
	c := startClosures(t)
	const one = "\t*to++ = [a](int x) { return x + a + 7001; };\n"
	c.save("one before", one, "\t*to++ = [a](int x) { return x - a * 2 + 7005; };\n"+one)
	pid := c.next()["pid"]
	said := c.saves("It waits", "main.cpp", "{ return x + a + 7001; }", "{ "+null+" return x + a + 7001; }")
	c.matches(said, `the program crashed \(segmentation fault\) in make\(.*lambda.* at main\.cpp:\d+`)
	c.edit("main.cpp", "{ "+null+" return x + a + 7001; }", "{ return x + a + 7001; }")
	c.check("after the crash")
	c.want(c.next(), "pid", pid)
}

// A function of a new file crashes, and again after it moved to another one.
func TestCrashNewFile(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
	a.counts("extra", 2)
	const good, bad = "return ++calls * 1000 + add(x);", null + " return ++calls * 1000 + add(x);"
	a.matches(a.saves("It waits", "new.cpp", good, bad), `segmentation fault\) in from_new_file\(int\) at new\.cpp:3, called by extra\(\) at main\.cpp`)
	a.matches(a.saves("the program goes on", "new.cpp", bad, good), `from_new_file\(int\) runs again`)
	was := a.counts("extra", 2)

	const moved = "int from_new_file(int x) { " + good + " }\n"
	said := a.both(map[string]string{"new.cpp": a.read("new.cpp", moved, "", "static int calls = 0;\n", ""), "other.cpp": a.read("other.cpp") + "#include \"new.h\"\nstatic int calls = 0;\n" + moved})
	contains(t, said, "other.cpp has functions that were in new.cpp")
	a.matches(a.saves("It waits", "other.cpp", good, bad), `segmentation fault\) in from_new_file\(int\) at other\.cpp:\d+, called by extra\(\) at main\.cpp`)
	a.matches(a.saves("the program goes on", "other.cpp", bad, good), `from_new_file\(int\) runs again`)
	now := a.counts("extra", 2)
	a.want(now, "pid", first["pid"])
	if now.num("extra") < was.num("extra") {
		t.Errorf("calls began again: %v, then %v", was, now)
	}
}

// One file runs without optimisation, and main is optimised.
func TestCrashDeoptimized(t *testing.T) {
	t.Parallel()
	a := buildOptimised(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	first := a.next()
	a.switched("deoptimize", "work.cpp")
	const good, bad = "x * by + (x ^ by) % 3", null + " return x * by + (x ^ by) % 3"
	a.matches(a.saves("It waits", "work.cpp", "return "+good, bad), `segmentation fault\) in scaled\(int, int\) at work\.cpp`)
	a.matches(a.saves("the program goes on", "work.cpp", bad, "return "+good), `scaled\(int, int\) runs again`)
	a.switched("optimize", "work.cpp")
	st := a.next()
	for k, v := range first {
		if k != "tick" && k != "counter" && k != "seen" && st[k] != v {
			t.Errorf("%s is %s, and was %s", k, st[k], v)
		}
	}
	a.want(st, "counter", st["tick"])

	// A restart that fails leaves it as it is, and the next one ends it.
	a.switched("deoptimize", "work.cpp")
	const more = good + " + 1000"
	a.patched(a.edit("work.cpp", good, more), "scaled(int, int)")
	contains(t, a.edit("work.cpp", more, more+" +"), "compile error")
	if out, err := a.hcc("restart"); err == nil {
		t.Errorf("restarted with a mistake in the file: %s", out)
	}
	contains(t, a.edit("work.cpp", more+" +", more), "no function changed")
	st = a.next()
	a.want(st, "how", "plain/plain", "scaled", "2035", "pid", first["pid"])
	a.want(a.restartAlong(st), "how", "fast/fast", "scaled", "2035")
}

// The debugger sees the crash first.
func TestDebuggerCrash(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := startProgram(t, "files")
		first := a.next()
		d := a.debug(name)
		from, mark := d.send("continue")
		a.edit("other.cpp", "\treturn counter;", "\t"+null+"\n\treturn counter;")
		d.want(d.answer(from, mark), "SIGSEGV", "other_bump")
		d.run(func() {
			a.waitLog("It waits")
			a.matches(a.saves("the program goes on", "other.cpp", null+"\n", ""), `other_bump\(\) runs again`)
			a.next()
		})
		d.detach()
		a.want(a.next(), "pid", first["pid"])
	})
}
