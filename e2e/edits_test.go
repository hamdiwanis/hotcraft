package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const sigterm = syscall.SIGTERM

func TestBody(t *testing.T) {
	t.Parallel()
	a := start(t)
	before := a.next()
	a.want(before, "label", "v1", "ratio", "0.50")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	after := a.next()
	a.want(after, "label", "v2", "pid", before["pid"])
	if after.num("tick") <= before.num("tick") || after.num("counter") != after.num("tick") {
		t.Errorf("state was lost: %v, then %v", before, after)
	}
	a.patched(a.edit("main.cpp", `return 0.5`, `return 0.25`), "ratio()")
	a.want(a.next(), "ratio", "0.25", "label", "v2")
	// Back to the original text: compared with what is live, it changed.
	a.patched(a.edit("main.cpp", `"v2"`, `"v1"`), "label()")
	a.want(a.next(), "label", "v1", "ratio", "0.25")
	if said := a.edit("main.cpp", "// EXTRA", "// EXTRA\n// moves the lines below\n"); !strings.Contains(said, "no function changed") {
		t.Errorf("a comment: %s", said)
	}
	if said := a.edit("main.cpp", `return "v1";`, `return "v1"`); !strings.Contains(said, "compile error") {
		t.Errorf("a syntax error: %s", said)
	}
	a.want(a.next(), "label", "v1")
	a.patched(a.edit("main.cpp", `return "v1"`, `return "v3";`), "label()")
	a.want(a.next(), "label", "v3", "pid", before["pid"])
}

// Statics keep their values, and those with the same name in another file
// are left alone.
func TestState(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.patched(a.edit("main.cpp", "counter += 1;", "counter += 1 + 0 * x + 100000;"), "step(int)")
	st := a.next()
	n := st.num("tick")
	if st.num("calls") != n || st.num("tls") != n || st.num("total") != 1000+n || st.num("other") != 500+n {
		t.Errorf("a static, thread-local or global lost its value: %v", st)
	}
	if c := st.num("counter"); c < 100000 || c%100000 != n {
		t.Errorf("counter=%d at tick %d", c, n)
	}
	a.patched(a.edit("other.cpp", "counter += 1;", "counter += 1; counter += 1000000;"), "other_bump()")
	st = a.next()
	if o := st.num("other"); o < 1000000 || o%1000000 != 500+st.num("tick") {
		t.Errorf("other.cpp's counter: %v", st)
	}
	a.patched(a.edit("util.c", "n++;", "n++; n += 100000;"), "c_next")
	st = a.next()
	if c := st.num("c") % 100000; c > 0 && c != 7000+st.num("tick") {
		t.Errorf("util.c's n: %v", st)
	}
	if said := a.edit("main.cpp", "int total = 1000;", "int total = 5;"); !strings.Contains(said, "kept the current value") {
		t.Errorf("a new initial value: %s", said)
	}
	st = a.next()
	if st.num("total") != 1000+st.num("tick") {
		t.Errorf("total: %v", st)
	}
}

func TestVirtualAndPointers(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.want(a.next(), "area", "9", "twice", "10", "lookup", "20")
	a.patched(a.edit("other.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.patched(a.edit("main.cpp", "x * 2", "x * 200"), "twice(int)")
	a.want(a.next(), "area", "10", "twice", "1000")
	a.patched(a.edit("main.cpp", "{10, 20, 30, 40}", "{10, 21, 30, 40}"), "lookup(int)")
	a.want(a.next(), "lookup", "21")
	// Again, over the first patch.
	a.patched(a.edit("other.cpp", "side * side + 1", "side + 1"), "Square::area() const")
	a.want(a.next(), "area", "4")
}

func TestExceptions(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.want(a.next(), "guarded", "2/-31")
	// Thrown by patched code, through its destructors, to code that isn't.
	a.patched(a.edit("other.cpp", `runtime_error("odd")`, `out_of_range("oddly")`), "risky(int)")
	a.want(a.next(), "guarded", "2/-51")
	// Caught by patched code, with a local object to unwind.
	a.patched(a.edit("other.cpp", "* 10 - unwound", "* 100 - unwound"), "guarded(int)")
	a.want(a.next(), "guarded", "2/-501")
	a.patched(a.edit("other.cpp", "} catch (const std::exception &e) {", "} catch (const std::logic_error &e) {\n\t\treturn -77;\n\t} catch (const std::exception &e) {"), "guarded(int)")
	a.want(a.next(), "guarded", "2/-77")

	a.patched(a.edit("other.cpp", "const std::logic_error &e", "const std::range_error &e"), "guarded(int)")
	if now := a.next(); now["guarded"] == "2/-77" {
		t.Errorf("the old type is still caught: %v", now)
	}
}

func TestNewThings(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.want(a.next(), "extra", "0")
	a.patched(a.edit("main.cpp",
		"// EXTRA", `#include <map>
static int seen = 40;
static int helper(int x) { static int n; n++; return x + n * 0 + (int)strtol("2", nullptr, 10); }
// EXTRA`,
		"int extra() { return 0; }", `int extra() {
	std::map<std::string, int> m;
	m["a"] = helper(1);
	m["b"] = ++seen;
	return m["a"] * 1000 + m["b"] - m["b"] + (getppid() > 0 ? 7 : 0);
}`), "extra()", "*")
	a.want(a.next(), "extra", "3007")
	// What the first patch added belongs to the program now.
	a.patched(a.edit("main.cpp", "m[\"b\"] - m[\"b\"]", "(m[\"b\"] > 41)"), "extra()")
	a.want(a.next(), "extra", "3008")
	a.patched(a.edit("main.cpp", "return x + n * 0", "return x + 1 + n * 0"), "helper(int)")
	a.want(a.next(), "extra", "4008")
}

func TestHeader(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.want(a.next(), "scaled", "7")
	a.patched(a.edit("app.h", "x * 1", "x * 3"), "scale(int)")
	a.want(a.next(), "scaled", "21")
}

// Changes that would break the objects the program already has are refused,
// and the program goes on.
func TestRestart(t *testing.T) {
	t.Parallel()
	a := start(t)
	for _, c := range []struct{ file, old, new, why string }{
		{"app.h", "int a, b;", "int a, b, c;", "the layout of Pair changed"},
		{"app.h", "int side = 3;", "long side = 3;", "the layout of Shape changed"},
		{"app.h", "virtual int area() const { return 0; }", "virtual int grow() { return 1; }\n\tvirtual int area() const { return 0; }", "the virtual functions of a class changed"},
		{"main.cpp", "static int counter = 0;", "static long counter = 0;", "the type of counter changed"},
		{"main.cpp", "Pair pair = {1, 2};", "Pair pair = {atoi(\"1\"), 2};", "runs at startup"},
	} {
		said := a.edit(c.file, c.old, c.new)
		if !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
			t.Errorf("%s: want %q, got %s", c.new, c.why, said)
		}
		a.edit(c.file, c.new, c.old)
	}
	before := a.next()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "pid", before["pid"])
}

// TestSlowSave saves files in ways that let hotcraft see them half done. It
// must wait for the end, and say nothing about the rest.
func TestSlowSave(t *testing.T) {
	t.Parallel()
	a := start(t)
	label := func(from, to string) string { return a.edit("main.cpp", `"`+from+`"`, `"`+to+`"`) }
	// The file stays empty for a while.
	for i, d := range []time.Duration{15, 40, 80, 300} {
		a.slow = d * time.Millisecond
		v := itoa(i + 1)
		a.patched(label("v"+v, "v"+itoa(i+2)), "label()")
	}
	a.slow = 0
	// The next save comes while the last one compiles.
	p := filepath.Join(a.dir, "main.cpp")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 5; i < 9; i++ {
		go func() {
			time.Sleep(time.Duration(60*(i-4)) * time.Millisecond)
			os.WriteFile(p+".new", []byte(strings.Replace(string(b), `"v5"`, `"v`+itoa(i+1)+`"`, 1)), 0o644)
			os.Rename(p+".new", p)
		}()
	}
	from := len(a.snapshot(&a.log))
	a.poll("the last save to be live", func() bool { return a.next()["label"] == "v9" })
	for _, l := range a.snapshot(&a.log)[from:] {
		if strings.Contains(l, "✗") || strings.Contains(l, "no function changed") {
			t.Errorf("hotcraft said %q", l)
		}
	}
}

// TestStartup edits functions in a program with much startup code. Found with
// btop, where nearly every edit was refused.
func TestStartup(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "startup")
	// One more string in the file renumbers the startup functions after it.
	a.patched(a.edit("main.cpp", `return "up"; }`, `return "UP"; }`), "word()")
	a.want(a.next(), "word", "UP", "dir", "down", "n", "12")
	// A function with a static that is destroyed at exit. twice<int> differs
	// between the files, but nobody edited it.
	said := a.edit("main.cpp", `+ "/" +`, `+ ":" +`)
	a.patched(said, "lookup", "*")
	if strings.Contains(said, "twice") {
		t.Errorf("patched a function nobody edited: %s", said)
	}
	a.want(a.next(), "lookup", "one:2", "other", "21.000000")
	// A new variable moves its neighbours. Their values didn't change.
	said = a.edit("main.cpp", "std::string lookup(int n) {\n", "std::string lookup(int n) {\n\tstatic bool called = true;\n\tstatic int calls;\n\tcalls += called;\n")
	a.patched(said, "lookup", "*")
	if strings.Contains(said, "kept") {
		t.Errorf("no initial value changed: %s", said)
	}
	// Startup code that really changed still needs a restart.
	if said = a.edit("main.cpp", `std::string title = "title";`, `std::string title = "a longer title";`); !strings.Contains(said, "startup") {
		t.Errorf("a changed initial value was not refused: %s", said)
	}
}

// TestRunning edits a loop in main. Where the new version can't take over in
// the middle, hotcraft has to say that the edit has no effect.
func TestRunning(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "startup")
	a.patched(a.edit("main.cpp", `return "up"; }`, `return "UP"; }`), "word()")
	time.Sleep(1500 * time.Millisecond)
	if n := a.snapshot(&a.notes); len(n) > 0 {
		t.Errorf("word() is called all the time, but: %s", n)
	}
	a.moves("main.cpp", `"tick=%d word`, `"tock=%d word`)
	a.poll("the new loop", func() bool { return a.next()["tock"] != "" })
	said := a.edit("main.cpp", "int tick = 1;", "int tick = 2;")
	if strings.Contains(said, "patched") || !strings.Contains(said, "main keeps its old code") || !strings.Contains(said, "its loop doesn't come back there") || !strings.Contains(said, "-build") {
		t.Errorf("an edit in main has no effect, but: %s", said)
	}
	if st := a.next(); st["tock"] == "" {
		t.Errorf("the old loop is gone: %v", st)
	}
	said = a.edit("main.cpp", "int tick = 2;", "int tick = 3;", `return "UP"; }`, `return "Up"; }`)
	a.patched(said, "word()")
	if !strings.Contains(said, "main keeps its old code") {
		t.Errorf("no word about main: %s", said)
	}
	a.want(a.next(), "word", "Up")
	if said = a.edit("main.cpp", "int tick = 3;", "int tick = 1;"); strings.Contains(said, "keeps its old code") {
		t.Errorf("main is what it was before, but: %s", said)
	}
	a.moves("main.cpp", `"tock=%d word`, `"tack=%d word`)
	time.Sleep(1500 * time.Millisecond)
	if n := a.snapshot(&a.notes); strings.Contains(strings.Join(n, "\n"), "old code") {
		t.Errorf("a hint without a reason: %s", n)
	}
}

// TestUndo saves texts that the files had before.
func TestUndo(t *testing.T) {
	a := start(t)
	edit := func(again bool, file string, pairs ...string) string {
		t.Helper()
		said := a.edit(file, pairs...)
		if strings.Contains(said, " done before)") != again {
			t.Errorf("compiled before should be %v: %s", again, said)
		}
		return said
	}
	a.patched(edit(false, "main.cpp", `"v1"`, `"v2"`), "label()")
	a.patched(edit(false, "main.cpp", `"v2"`, `"v3"`), "label()")
	said := edit(true, "main.cpp", `"v3"`, `"v2"`)
	a.patched(said, "label()")
	t.Log(said)
	a.want(a.next(), "label", "v2")
	a.patched(edit(false, "main.cpp", "x * 2", "x * 7"), "twice(int)")
	a.patched(edit(true, "main.cpp", `"v2"`, `"v3"`, "x * 7", "x * 2"), "label()", "twice(int)")
	a.want(a.next(), "label", "v3", "twice", "10")

	a.patched(edit(false, "app.h", "x * 1", "x * 3"), "scale(int)")
	a.patched(edit(false, "main.cpp", `"v3"`, `"v2"`), "label()")
	a.patched(edit(true, "main.cpp", `"v2"`, `"v3"`), "label()")
	a.patched(edit(true, "app.h", "x * 3", "x * 1"), "scale(int)")
	if st := a.next(); st["label"] != "v3" || st["scaled"] == "" {
		t.Error(st)
	}

	if said := edit(false, "app.h", "int a, b;", "int a, b, c;"); !strings.Contains(said, "not patched") {
		t.Error(said)
	}
	if said := edit(true, "app.h", "int a, b, c;", "int a, b;"); !strings.Contains(said, "no function changed") {
		t.Error(said)
	}
	a.patched(edit(true, "main.cpp", `"v3"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "bad", "0")
}

func TestPrecompiled(t *testing.T) {
	t.Parallel()
	a := startMode(t, "startup", "all")
	ready := func() int {
		n := 0
		for _, l := range a.snapshot(&a.fast) {
			if strings.Contains(l, " main.cpp are faster now") {
				n++
			}
		}
		return n
	}
	const fast = "with precompiled headers"
	a.poll("the faster compile", func() bool { return ready() == 1 })
	from := len(a.snapshot(&a.cc))
	said := a.edit("main.cpp", `return "up"; }`, `return "UP"; }`)
	a.patched(said, "word()")
	if !strings.Contains(said, "(1 of 1 "+fast) {
		t.Errorf("the normal compile was used: %s", said)
	}
	if len(a.shown(from, "main.cpp")) == 0 {
		t.Error("no command for main.cpp")
	}

	// A mistake is reported with its place in the original file.
	said = a.edit("main.cpp", `return "UP"; }`, `return "UP" }`)
	if !strings.Contains(said, "compile error") || !strings.Contains(said, filepath.Join(a.dir, "main.cpp")+":23:") {
		t.Errorf("no compile error at main.cpp:23: %s", said)
	}
	said = a.edit("main.cpp", `return "UP" }`, `return "Up"; }`)
	a.patched(said, "word()")
	if !strings.Contains(said, fast) {
		t.Errorf("a mistake ended the faster compile: %s", said)
	}

	// The precompiled header is out of date when one of its files changes,
	// or the includes do.
	said = a.edit("shared.h", "return x + x;", "return x + x + x;")
	a.patched(said, "twice", "*")
	if strings.Contains(said, fast) {
		t.Errorf("a header changed, but the old one was used: %s", said)
	}
	a.poll("the faster compile with the new header", func() bool { return ready() == 2 })
	said = a.edit("main.cpp", "#include <cstdio>\n", "#include <cmath>\n#include <cstdio>\n", `return "Up"; }`, `return std::sqrt(4.0) == 2 ? "root" : "no"; }`)
	a.patched(said, "word()", "*")
	if strings.Contains(said, fast) {
		t.Errorf("the includes changed, but the old ones were used: %s", said)
	}
	a.poll("the faster compile with the new include", func() bool { return ready() == 3 })
	said = a.edit("main.cpp", `? "root"`, `? "ROOT"`)
	a.patched(said, "word()")
	if !strings.Contains(said, fast) {
		t.Errorf("the normal compile was used: %s", said)
	}
	a.want(a.next(), "word", "ROOT", "lookup", "one/3")
	a.runsCommands()
}
