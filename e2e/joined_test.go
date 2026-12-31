package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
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
	same("scaled", "6035", "how", "plain/plain")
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
	c.matches(said, `the program crashed \(segmentation fault\) in make\(.*(lambda|\$_0).* at main\.cpp:\d+`)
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
	contains(t, said, "other.cpp has functions or variables that were in new.cpp")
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

// Replaced optimised code called what crashed, and goes on after the fix. So the
// fix can't change what that code was compiled for.
func TestCrashInOldCode(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"main.cpp": `#include <stdio.h>
#include <unistd.h>
int works(int);
char held[1000];
int main(int, char **argv) {
	snprintf(held, sizeof held, "%s/held", argv[1]);
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d works=%d\n", tick, (int)getpid(), works(tick));
		fflush(stdout);
		usleep(5000);
	}
}
`,
		"plain.cpp": "int plain(int x) { return 5; }\n",
		"fast.cpp": `#include <unistd.h>
extern char held[];
int plain(int);
__attribute__((noinline)) static int helper(int x) { return x ? 1 : 7; }
int works(int x) {
	int r = helper(x);
	while (access(held, F_OK) == 0) usleep(1000);
	r += plain(x);
	return r * 100 + helper(x + 1);
}
`}, func(name string) []string {
		if name == "fast.cpp" {
			return []string{"-g", "-O2"}
		}
		return []string{"-g", "-O0"}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.want(first, "works", "601")
	a.write("held", "")
	a.poll("the program to wait", func() bool {
		n := len(a.snapshot(&a.out))
		time.Sleep(200 * time.Millisecond)
		return len(a.snapshot(&a.out)) == n
	})
	a.patched(a.edit("fast.cpp", "r * 100", "r * 200"), "works(int)")
	a.patched(a.edit("plain.cpp", "return 5;", null+" return 5;"), "plain(int)")
	from := len(a.snapshot(&a.log))
	os.Remove(filepath.Join(a.dir, "held"))
	a.waitLogFrom(from, "It waits")

	const helper, other = "return x ? 1 : 7;", "return x ? 2 : 7;"
	said := a.both(map[string]string{"plain.cpp": a.read("plain.cpp", null, ""), "fast.cpp": a.read("fast.cpp", helper, other)})
	running := "a function that crashed"
	if runtime.GOOS == "darwin" { // the agent looks behind the signal handler
		running = "works(int)"
	}
	contains(t, said, running+" is running, and its old code doesn't go with the new")
	printed := len(a.snapshot(&a.out))
	a.matches(a.saves("the program goes on", "fast.cpp", other, helper), `plain\(int\) runs again`)
	a.want(a.next(), "works", "1201", "pid", first["pid"])
	a.want(parse(a.snapshot(&a.out)[printed]), "works", "601") // the old code ended as it began
	a.patched(a.edit("fast.cpp", helper, other), "helper(int)", "*")
	a.want(a.next(), "works", "1402", "pid", first["pid"])
}

// The loop of main goes on in code with other numbers for its lambdas.
func TestLoopClosure(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	const one = "\t\tcounter += [](int n) { return n; }(1);\n"
	a.patched(a.edit("main.cpp", "\t\tcounter += 1;\n", "\t\tfflush(stderr);\n"+one), "main")
	a.patched(a.edit("main.cpp", one, "\t\ttotal += [](int n) { return n * 1000; }(tick > 0);\n"+one), "main")
	a.next()
	st := a.next()
	if st["pid"] != first["pid"] || st.num("counter") < st.num("tick") || st.num("total") < 2000 {
		t.Errorf("%v", st)
	}

	// Then it uses a new global that has to be set up.
	a.patched(a.edit("main.cpp", oldExtra, "static int added = getpid() ? 7 : 0;\n"+oldExtra, one, one+"\t\ttotal = -added;\n"), "main")
	a.next()
	st = a.next()
	a.want(st, "total", "-6", "pid", first["pid"]) // step adds 1
	if st.num("counter") < st.num("tick") {
		t.Errorf("%v", st)
	}
}

// Breakpoints in a loop that moved, in a lambda that got another number, and
// after a restart without a build.
func TestDebuggerJoined(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := startBuild(t, "files")
		first := a.next()
		stops := func(text, print string) (*debugger, int) {
			t.Helper()
			d := a.debug(name)
			at := a.line("main.cpp", text)
			d.breakAt("main.cpp", at)
			line := fmt.Sprintf("main.cpp:%d", at)
			said := d.do("continue")
			if !strings.Contains(said, line) {
				said = d.do("continue") // lldb stops at the next line of main first
			}
			d.want(said, line)
			d.want(d.do("bt"), "main")
			n := d.print(print)
			d.deleteAll()
			return d, n
		}

		const one = "\t\tcounter += [](int n) { return n; }(1);\n"
		a.patched(a.edit("main.cpp", "\t\tcounter += 1;\n", "\t\tfflush(stderr);\n"+one), "main")
		a.patched(a.edit("main.cpp", one, "\t\ttotal += [](int more) {\n\t\t\treturn more * 1000;\n\t\t}(tick > 0);\n"+one), "main")
		d, n := stops("int calls = step(1);", "counter")
		if n < first.num("counter") {
			t.Errorf("counter is %d after %v", n, first)
		}
		d.run(func() { a.next() })
		d.detach()
		a.next()
		d, n = stops("return more * 1000;", "more")
		if n != 1 {
			t.Errorf("more is %d", n)
		}
		d.run(func() {
			a.patched(a.edit("main.cpp", "return more * 1000;", "return more * 2000;"), "*")
			a.next()
		})
		d.detach()

		now := a.restartAlong(a.next())
		d, n = stops("return more * 2000;", "more")
		if n != 1 {
			t.Errorf("more is %d after the restart", n)
		}
		d.detach()
		a.want(a.next(), "pid", now["pid"])
	})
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
