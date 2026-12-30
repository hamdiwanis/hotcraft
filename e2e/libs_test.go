package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type target struct {
	name    string
	sources []string
	flags   []string // nil for a program
	with    []string
}

func library(name string) string {
	if runtime.GOOS == "darwin" {
		return "lib" + name + ".dylib"
	}
	return "lib" + name + ".so"
}

func buildLibs(t *testing.T) *app { return buildLibsWith(t) }

func buildLibsWith(t *testing.T, options ...string) *app {
	t.Helper()
	return buildTargets(t, "libs", options,
		target{library("other"), []string{"unrelated.cpp"}, []string{"-fPIC"}, nil},
		target{library("engine"), []string{"common.cpp", "engine.cpp"}, []string{"-fPIC", `-DWHERE="engine"`}, nil},
		target{library("plugin"), []string{"common.cpp", "plugin.cpp"}, []string{"-fPIC", `-DWHERE="plugin"`}, []string{"-lengine"}},
		target{"app", []string{"common.cpp", "main.cpp"}, nil, []string{"-lengine"}})
}

func buildTargets(t *testing.T, from string, options []string, targets ...target) *app {
	t.Helper()
	dir := tempDir(t)
	a := &app{t: t, dir: dir, done: make(chan error, 1)}
	files, _ := filepath.Glob("testdata/" + from + "/*")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type entry struct {
		Directory string   `json:"directory"`
		File      string   `json:"file"`
		Arguments []string `json:"arguments"`
	}
	cxx := env("CXX", "c++")
	var db []entry
	script := "set -e\ncd '" + dir + "'\n[ ! -e slow ] || sleep 2\n"
	rpath, shared := "-Wl,-rpath,$ORIGIN", func(string) []string { return []string{"-shared"} }
	if runtime.GOOS == "darwin" {
		rpath, shared = "-Wl,-rpath,@executable_path", func(name string) []string { return []string{"-dynamiclib", "-install_name", "@rpath/" + name} }
	}
	for _, g := range targets {
		link := append([]string{cxx, "-g", "-o", g.name}, "-pthread")
		if g.flags != nil {
			link = append(link, shared(g.name)...)
		}
		for _, src := range g.sources {
			o := filepath.Join(g.name+".dir", src+".o")
			args := append(slices.Concat([]string{cxx, "-std=c++17", "-g", "-O0"}, options, g.flags), "-c", src, "-o", o)
			db = append(db, entry{dir, filepath.Join(dir, src), args})
			link = append(link, o)
			script += fmt.Sprintf("mkdir -p %[1]s.dir\n[ %[2]s -nt %[3]s ] && [ %[2]s -nt shared.h ] || %[4]s\n", g.name, o, src, quote(args))
		}
		link = append(append(link, "-L.", rpath, "-ldl"), g.with...)
		script += quote(link) + "\n"
	}
	b, _ := json.Marshal(db)
	for name, text := range map[string]string{"build.sh": script, "compile_commands.json": string(b)} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a.sh("sh", "build.sh")
	return a
}

func quote(args []string) string {
	var out []string
	for _, a := range args {
		out = append(out, "'"+a+"'")
	}
	return strings.Join(out, " ")
}

func startLibs(t *testing.T, flags ...string) *app {
	t.Helper()
	a := buildLibs(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), flags, a.dir)
	return a
}

func (a *app) loads(yes bool) state {
	a.t.Helper()
	p := filepath.Join(a.dir, "load")
	from := len(a.snapshot(&a.out))
	if yes {
		a.touch("load")
	} else if err := os.Remove(p); err != nil {
		a.t.Fatal(err)
	}
	var st state
	a.poll("the plugin", func() bool {
		out := a.snapshot(&a.out)
		i := slices.IndexFunc(out[from:], func(l string) bool { return strings.Contains(l, "tick=") && strings.Contains(l, " plugin=") == yes })
		if i >= 0 {
			st = parse(out[from+i])
		}
		return i >= 0
	})
	return st
}

func (a *app) loadsPatched(funcs ...string) state {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	st := a.loads(true)
	if said := a.waitLogFrom(from, "loaded just now"); !strings.Contains(said, "in "+library("plugin")) {
		a.t.Errorf("hotcraft said %q", said)
	} else {
		a.patched(said, funcs...)
	}
	return st
}

func (a *app) rewrite(file, old, new string) {
	a.t.Helper()
	p := filepath.Join(a.dir, file)
	b, err := os.ReadFile(p)
	if err != nil || strings.Count(string(b), old) != 1 {
		a.t.Fatalf("%q isn't in %s once (%v)", old, file, err)
	}
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func TestLibrary(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	before := a.next()
	a.want(before, "area", "9", "risky", "-1/2", "guarded", "-30", "scaled", "7/7", "common", "app-v1/engine-v1")

	a.patched(a.edit("engine.cpp", "counter * 1", "counter * 1 + 100000"), "engine_tick()")
	st := a.next()
	n := st.num("tick")
	a.want(st, "pid", before["pid"], "counter", itoa(n), "engine", itoa(100500+n), "total", itoa(1000+n)+"/"+itoa(1000+n), "tls", itoa(n)+"/"+itoa((40+n)*1000+n))

	a.patched(a.edit("engine.cpp", "engine_total * 1", "engine_total * 2", "own_tls * 1000 + engine_tls", "own_tls * 1000 + engine_tls + 500"), "engine_tls_seen()", "engine_total_seen()")
	st = a.next()
	n = st.num("tick")
	a.want(st, "total", itoa(1000+n)+"/"+itoa(2000+2*n), "tls", itoa(n)+"/"+itoa((40+n)*1000+n+500))

	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.patched(a.edit("engine.cpp", `runtime_error("odd")`, `out_of_range("oddly")`), "engine_risky(int)")
	a.want(a.next(), "area", "10", "risky", "-2/2", "guarded", "-50")

	// The variable of tally is one for the program and the library.
	a.patched(a.edit("shared.h", "x * 1", "x * 3"), "scale(int)")
	st = a.next()
	a.want(st, "scaled", "21/21")
	before = st
	a.patched(a.edit("engine.cpp", "return ++tally();", "tally() += 1; return tally();"), "engine_tally()")
	a.patched(a.edit("main.cpp", "return ++tally();", "tally() += 1; return tally();"), "app_tally()")
	st = a.next()
	n = st.num("tick")
	a.want(st, "tally", itoa(2*n-1)+"/"+itoa(2*n))
	if said := a.edit("engine.cpp", "static int counter = 500;", "static int counter = 5;"); !strings.Contains(said, "kept the current value of counter") {
		t.Errorf("a new initial value: %s", said)
	}
}

func TestLibraryNewThings(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	from := len(a.snapshot(&a.log))
	a.rewrite("engine.cpp", "int engine_scaled()", "static int fresh = 70;\nint engine_fresh() { static std::string s = \"four\"; return ++fresh * 0 + counter * 0 + (int)s.size(); }\nint engine_scaled()")
	a.rewrite("shared.h", "int engine_scaled();", "int engine_scaled();\nint engine_fresh();")
	a.rewrite("main.cpp", "int extra() { return 0; }", "int extra() { return engine_fresh() * 10; }")
	a.poll("the new function", func() bool { return a.next()["extra"] == "40" })
	for _, l := range a.snapshot(&a.log)[from:] {
		if strings.Contains(l, "✗") || strings.Contains(l, "↻") {
			t.Errorf("hotcraft said %q", l)
		}
	}
	a.waitLog("patched extra()")
	a.patched(a.edit("engine.cpp", "counter * 0 + (int)", "counter * 0 + 1 + (int)"), "engine_fresh()")
	a.want(a.next(), "extra", "50")
}

// TestLibraryNewGlobals adds globals with a constructor to libraries. The code
// that sets them up can touch the variables of any module.
func TestLibraryNewGlobals(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.loads(true)
	before := a.next()
	a.patched(a.edit("engine.cpp", "int engine_total = 1000;", "static std::string label = \"label \" + std::to_string(engine_press());\nint engine_total = 1000;",
		"counter * 1;", "counter * 1 + 100000 * (int)label.size();"), "engine_tick()")
	st := a.next()
	a.want(st, "engine", itoa(700500+st.num("tick")), "pid", before["pid"])

	// The program and the library share an inline one.
	a.edit("shared.h", "int engine_tick();", "int engine_tick();\ninline std::string both = std::to_string(12345);")
	a.patched(a.edit("engine.cpp", "return scale(7);", "return scale(7) + 100 * (int)both.size();"), "engine_scaled()")
	var too []string
	if strings.Contains(env("CXX", "c++"), "clang") {
		too = []string{"*"} // clang gives main another stack frame then, and compiles functions of the library in another way
	}
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { both.resize(9); return (int)both.size(); }"), append([]string{"extra()"}, too...)...)
	a.next()
	a.want(a.next(), "extra", "9", "scaled", "7/907")

	for _, c := range []struct{ file, old, new, why string }{
		{"main.cpp", "int extra() {", "static int early = engine_tick();\nint extra() {", "the new global early can't be set up while the program runs: it uses "},
		{"engine.cpp", "int engine_press() {", "static thread_local int each;\nint engine_press() { each++;", "new thread-local variable in a library: each"},
	} {
		if said := a.edit(c.file, c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
			t.Errorf("%s: want %q, got %s", c.new, c.why, said)
		}
		a.edit(c.file, c.new, c.old)
	}

	// dlclose destroys the new one, with code from the patch.
	a.patched(a.edit("plugin.cpp", "extern \"C\" int plugin_part() { return part.size; }", "static Named more{std::to_string(90)};\nextern \"C\" int plugin_part() { return part.size + (int)more.text.size(); }"), append([]string{"plugin_part"}, too...)...)
	a.want(a.next(), "part", "6")
	a.loads(false)
	from := len(a.snapshot(&a.log))
	a.want(a.loads(true), "part", "4")
	a.waitLogFrom(from, "more can't be set up while a library is loaded")
	a.patched(a.edit("plugin.cpp", "return part.size +", "return part.size + 1 +"), append([]string{"plugin_part"}, too...)...)
	a.want(a.next(), "part", "7", "pid", before["pid"], "extra", "9", "scaled", "7/907")
}

// New files can only join the program itself.
func TestLibraryNewFile(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	before := a.next()
	a.quiet(func() { a.write("sound.cpp", "int sound() { static int calls = 0; return ++calls * 1000 + 5; }\n") })
	press := func(call string) [2]string {
		return [2]string{"int engine_press() { return 1; }", "int " + call + ";\nint engine_press() { return " + call + "; }"}
	}
	use := press("sound()")
	a.refused(a.edit("engine.cpp", use[0], use[1]), "hotcraft can't add one to a library")
	a.edit("engine.cpp", use[1], use[0])
	said := a.edit("main.cpp", "int extra() { return 0; }", "int sound();\nint extra() { return sound(); }")
	a.patched(said, "extra()", "*")
	contains(t, said, "sound.cpp is new in the program")
	a.counts("extra", 5)
	a.patched(a.edit("sound.cpp", "1000 + 5", "1000 + 6"), "sound()")
	a.counts("extra", 6)
	a.patched(a.edit("engine.cpp", use[0], use[1]), "engine_press()") // now the program has it
	a.touch("press")
	a.poll("a call of engine_press", func() bool { return a.next()["pressed"] != "0" })
	a.counts("pressed", 6)
	a.edit("engine.cpp", use[1], use[0])

	a.write("music.cpp", "int music() { return 7; }\n")
	c := a.command("music.cpp", "-fPIC")
	c.Arguments[len(c.Arguments)-1] = library("engine") + ".dir/music.cpp.o"
	contains(t, a.hears(func() { a.commands(func(db []command) []command { return append(db, c) }) }), "compile_commands.json has music.cpp now")
	a.refused(a.edit("main.cpp", "int extra() {", "int music();\nint extra() { return music();"), "music.cpp may have it, but it is built into a library")
	a.edit("main.cpp", "int music();\nint extra() { return music();", "int extra() {")
	use = press("music()")
	a.refused(a.edit("engine.cpp", use[0], use[1]), "hotcraft can't add one to a library")
	a.edit("engine.cpp", use[1], use[0])
	a.patched(a.edit("engine.cpp", "counter * 1;", "counter * 2;"), "engine_tick()")
	a.want(a.next(), "pid", before["pid"])
	a.notAdvised()
}

func TestPlugin(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	before := a.next()

	said := a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	if !strings.Contains(said, "not in the running program now: plugin.cpp") || strings.Contains(said, "patched") {
		t.Errorf("the plugin isn't loaded: %s", said)
	}
	first := a.loadsPatched("plugin_tick")
	a.want(first, "plugin", "9012", "ptls", "71", "pname", "plugin-v1", "part", "4", "prisky", "-2/7", "pcommon", "plugin-v1")

	a.patched(a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + 3", "return own_tls;", "return own_tls + 1000;"), "plugin_tick", "plugin_tls")
	// The library has to destroy the new variable when it is closed.
	a.patched(a.edit("plugin.cpp", "return n.text.c_str();", "static Named more{\"plugin-v2\"};\n\tn.text = more.text;\n\treturn n.text.c_str();"), "plugin_name")
	a.patched(a.edit("plugin.cpp", `out_of_range("plugin")`, `runtime_error("plugin")`), "plugin_risky")
	st := a.next()
	n := st.num("tick") - first.num("tick")
	a.want(st, "plugin", itoa((901+n)*10+3), "ptls", itoa(1071+n), "pname", "plugin-v2", "prisky", "-1/7", "pid", before["pid"])

	a.want(a.loads(false), "spoiled", "0")
	said = a.edit("plugin.cpp", "counter * 10 + 3", "counter * 10 + 4")
	if !strings.Contains(said, "not in the running program now: plugin.cpp") {
		t.Errorf("the plugin was closed: %s", said)
	}
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.want(a.next(), "spoiled", "0", "area", "10")

	a.want(a.loadsPatched("plugin_name", "plugin_risky", "plugin_tick", "plugin_tls"), "plugin", "9014", "ptls", "1071", "pname", "plugin-v2", "prisky", "-1/7", "spoiled", "0")
	a.patched(a.edit("plugin.cpp", "counter * 10 + 4", "counter * 10 + 5"), "plugin_tick")
	if st = a.next(); st.num("plugin")%10 != 5 || st["spoiled"] != "0" || st["pid"] != before["pid"] {
		t.Errorf("after the second load: %v", st)
	}
	a.touch("stop")
	a.ends(0)
	if out := a.snapshot(&a.out); out[len(out)-1] != "bye" {
		t.Errorf("the program ended with %q", out[len(out)-1])
	}
}

// The program doesn't ask before it uses the lowest file numbers.
func TestPluginTakenFiles(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.env = []string{"TAKE FILES=1"}
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	before := a.next()
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012")
	a.matches(a.saves("It waits", "engine.cpp", "side * side", "side * *(volatile int *)8"), `Square::area\(\) const`)
	a.saves("the program goes on", "engine.cpp", "side * *(volatile int *)8", "side * side + 1")
	a.want(a.next(), "area", "10", "pid", before["pid"])
}

// TestPluginAgain loads a library where the one before was, with none of its jumps.
func TestPluginAgain(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.touch("leave")
	st := a.loads(true)
	place := func() string {
		b, _ := os.ReadFile("/proc/" + st["pid"] + "/maps") // empty on macOS
		return regexp.MustCompile(`\S*-.*/libplugin.so\n`).FindString(string(b))
	}
	for i, was := range []string{"counter * 10 + 1", "counter * 10 + 3", "counter * 10 + 5"} {
		now := fmt.Sprintf("counter * 10 + %d", 2*i+2)
		a.patched(a.edit("plugin.cpp", was, now), "plugin_tick")
		at := place()
		a.loads(false)
		a.want(a.loadsPatched("plugin_tick"), "plugin", itoa(9012+2*i))
		if place() != at {
			t.Errorf("the library was at %s, and this only tests something if it is there again: %s", at, place())
		}
		a.patched(a.edit("plugin.cpp", now, fmt.Sprintf("counter * 10 + %d", 2*i+3)), "plugin_tick")
		if st := a.next(); st.num("plugin")%10 != 2*i+3 {
			t.Errorf("the edit after load %d has no effect: %v", i+2, st)
		}
	}
}

func TestPluginChurn(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.touch("churn")
	a.poll("some loads", func() bool { return a.next().num("loads") > 20 })
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	old := a.next()["old"]
	last := "side * side"
	for i := 0; i < 5; i++ {
		next := fmt.Sprintf("side * side + %d", i+1)
		a.rewrite("engine.cpp", last, next)
		a.poll("the edit", func() bool { return a.next()["area"] == itoa(10+i) })
		st := a.next()
		a.want(st, "old", old)
		last = next
		a.poll("more loads", func() bool { return a.next().num("loads") > st.num("loads")+5 })
	}
	a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + 3")
	a.poll("more loads", func() bool { return a.next().num("loads") > 100 })
	a.want(a.next(), "old", old)
	a.touch("stop")
	a.ends(0)
}

func TestPluginChurnDuringCompile(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.wrap(a.hold())
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.touch("churn")
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.poll("some loads", func() bool { return a.next().num("loads") > 20 })
	first := a.next()
	a.stalls("engine.cpp", "side * side", "side * side + 1")
	time.Sleep(6 * time.Second) // longer than a load waits
	st := a.next()
	a.want(st, "old", first["old"], "area", "9")
	a.release()
	a.poll("the edit", func() bool { return a.next()["area"] == "10" })
	a.poll("more loads", func() bool { return a.next().num("loads") > st.num("loads")+5 })
	a.want(a.next(), "old", first["old"], "pid", first["pid"])
	if n := st.num("loads") - first.num("loads"); n < 20 {
		t.Errorf("%d loads while hcc compiled", n)
	}
}

// many makes libraries that no source of the project is in.
func (a *app) many(n int) {
	a.t.Helper()
	dir := filepath.Join(a.dir, "many")
	src, lib := filepath.Join(a.dir, "nothing.c"), filepath.Join(dir, "0")
	if err := errors.Join(os.Mkdir(dir, 0o755), os.WriteFile(src, []byte("int nothing;\n"), 0o644)); err != nil {
		a.t.Fatal(err)
	}
	a.sh(env("CC", "cc"), "-shared", "-fPIC", "-o", lib, src)
	b, err := os.ReadFile(lib)
	for i := 1; i < n && err == nil; i++ {
		err = os.WriteFile(filepath.Join(dir, itoa(i)), b, 0o755)
	}
	if err != nil {
		a.t.Fatal(err)
	}
}

// Something else has the library open, so it stays.
func TestLibrariesClosedAllTheTime(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.touch("open and close")
	a.poll("some closes", func() bool { return a.next().num("closes") > 20 })
	first, last := a.next(), "side * side"
	for i := range 3 {
		next := fmt.Sprintf("side * side + %d", i+1)
		a.patched(a.edit("engine.cpp", last, next), "Square::area() const")
		last = next
		st := a.next()
		a.want(st, "area", itoa(10+i), "pid", first["pid"])
		a.poll("more closes", func() bool { return a.next().num("closes") > st.num("closes")+20 })
	}
}

func TestLibrariesClosedForAMoment(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.many(300)
	a.wrap(`case "$*" in *--version) ;; *) "$@" || exit 1; [ ! -e edited ] || touch compiled; exit;; esac`)
	a.start("off", nil, a.dir)
	a.touch("close many")
	a.poll("the libraries", func() bool { return a.next().num("unclosed") == 300 })
	a.patched(a.edit("main.cpp", "return 0; }", "return 1; }"), "extra()")
	before := a.next()
	a.touch("edited")
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	st := a.next()
	a.want(st, "area", "10", "pid", before["pid"])
	if st.num("unclosed") == 300 {
		t.Error("no library was closed")
	}
	if n := st.num("tick") - before.num("tick"); st.num("counter") != before.num("counter")+n {
		t.Errorf("the program lost its state: %v after %v", st, before)
	}
}

// levelled has a variable of the engine that the plugin reads as it is declared
// in shared.h.
func levelled(t *testing.T) *app {
	t.Helper()
	a := buildLibs(t)
	a.rewrite("shared.h", "extern int engine_total;", "extern int engine_total;\nextern int level;")
	a.rewrite("engine.cpp", "int engine_total = 1000;", "int engine_total = 1000;\nint level = 5;")
	a.rewrite("plugin.cpp", "return part.size;", "return part.size + level + scale(100);")
	a.sh("sh", "build.sh")
	return a
}

// TestPluginAfterRefused loads a library after saves that didn't get into the
// program. It has to go on with the old version of what they share.
func TestPluginAfterRefused(t *testing.T) {
	t.Parallel()
	a := levelled(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	as := func(part string) {
		t.Helper()
		from := len(a.snapshot(&a.log))
		a.want(a.loadsPatched("plugin_tick"), "plugin", "9012", "part", part)
		a.waitLogFrom(from, library("plugin")+" was loaded without the changes that didn't get into the program")
		a.loads(false)
	}

	if said := a.edit("shared.h", "extern int level;", "extern double level;", "x * 1", "x * 2"); !strings.Contains(said, "compile error") {
		t.Fatalf("engine.cpp still has an int: %s", said)
	}
	as("109")
	a.refused(a.edit("engine.cpp", "int level = 5;", "double level = 5;"), "the type of level changed")
	as("109")
	a.want(a.loads(true), "part", "109", "scaled", "7/7") // again, without a save
	a.edit("engine.cpp", "double level = 5;", "int level = 5;")
	a.patched(a.edit("shared.h", "extern double level;", "extern int level;"), "scale(int)")
	a.want(a.next(), "part", "209", "scaled", "14/14")
	a.loads(false)
	a.want(a.loadsPatched("scale(int)", "plugin_tick"), "part", "209", "scaled", "14/14")
}

// A crash report has the lines of such a library too.
func TestPluginAfterRefusedCrash(t *testing.T) {
	t.Parallel()
	a := levelled(t)
	a.rewrite("plugin.cpp", "\town_tls++;\n", "\town_tls++;\n\tif (!access(\"boom\", F_OK)) *(volatile int *)8 = 1;\n")
	a.rewrite("plugin.cpp", "#include <stdexcept>", "#include <stdexcept>\n#include <unistd.h>")
	a.sh("sh", "build.sh")
	a.cwd = a.dir
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.edit("shared.h", "extern int level;", "extern double level;", "x * 1", "x * 2")
	a.refused(a.edit("engine.cpp", "int level = 5;", "double level = 5;"), "the type of level changed")
	a.loadsPatched("plugin_tick")
	from := len(a.snapshot(&a.log))
	if err := os.WriteFile(filepath.Join(a.dir, "boom"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.waitLogFrom(from, fmt.Sprintf("in plugin_tick at plugin.cpp:%d", a.line("plugin.cpp", "boom")))
}

// TestPluginAfterRefusedAgain is about a script that starts the program again as
// it was built.
func TestPluginAfterRefusedAgain(t *testing.T) {
	t.Parallel()
	a := levelled(t)
	program := "./app '" + a.dir + "'\n"
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-exe", filepath.Join(a.dir, "app")}, a.script(program+program))
	a.watched(0, "watching")
	a.edit("shared.h", "extern int level;", "extern double level;", "x * 1", "x * 2")
	a.refused(a.edit("engine.cpp", "int level = 5;", "double level = 5;"), "the type of level changed")
	from := len(a.snapshot(&a.log))
	syscall.Kill(a.next().num("pid"), syscall.SIGTERM)
	a.watched(from, "started the program again")
	a.waitLogFrom(from, "the type of level changed")
	a.want(a.loads(true), "part", "109", "scaled", "7/7")
	a.waitLogFrom(from, library("plugin")+" was loaded without the changes that didn't get into the program")
	a.want(a.next(), "part", "109", "scaled", "7/7")
}

// A library that is loaded while hcc is paused doesn't get what waits.
func TestPluginPaused(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.patched(a.edit("shared.h", "x * 1", "x * 2"), "scale(int)")
	a.says("pause", "paused")
	a.change("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2", "return engine_scaled();", "return engine_scaled() + scale(100);")
	a.waits("plugin.cpp")
	a.want(a.loads(true), "plugin", "9011", "prisky", "-2/14")
	a.next()
	if st := a.next(); st.num("plugin")%10 != 1 {
		t.Errorf("patched while paused: %v", st)
	}
	a.waits("plugin.cpp")
	a.says("patch", "plugin_tick")
	if st := a.next(); st.num("plugin")%10 != 2 || st["prisky"] != "-2/214" {
		t.Errorf("not patched: %v", st)
	}
}

// TestPluginSavedMeanwhile saves a file of the library while the program doesn't
// run.
func TestPluginSavedMeanwhile(t *testing.T) {
	t.Parallel()
	const heap = "int extra() { free((void *)8); return 0; }"
	a := buildLibs(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
	a.saves("The next save starts it again", "main.cpp", "int extra() { return 0; }", heap)
	a.change("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.change("main.cpp", heap, "int extra() { return 1; }")
	a.waitLog("restarted · pid ")
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012", "extra", "1")
}

// stalls makes a change whose compile waits for release.
func (a *app) stalls(file, old, new string) {
	a.t.Helper()
	a.calls()
	a.touch("hold")
	a.rewrite(file, old, new)
	a.poll("the compile", func() bool { return len(a.called()) > 0 })
}

// TestPluginDuringCompile loads a library while hcc waits for a compiler. It
// gets the changes that are compiled already, before its code runs.
func TestPluginDuringCompile(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.wrap(a.hold())
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")

	for i, c := range []struct{ file, old, new, patched string }{
		{"main.cpp", "int extra() { return 0; }", "int extra() { return 1; }", "extra()"},
		{"plugin.cpp", "counter * 10 + 2", "counter * 10 + 3", "plugin_tick"},
		{"common.cpp", `WHERE "-v1"`, `WHERE "-v2"`, "common_name()"},
	} {
		a.stalls(c.file, c.old, c.new)
		from, t0 := len(a.snapshot(&a.log)), time.Now()
		a.want(a.loadsPatched("plugin_tick"), "plugin", itoa([]int{9012, 9012, 9013}[i]), "pcommon", "plugin-v1")
		if d := time.Since(t0); d > 3*time.Second {
			t.Errorf("the program waited %v for the compile of %s", d, c.file)
		}
		from = a.after(from, "loaded just now") + 1
		a.release()
		a.waitLogFrom(from, "patched "+c.patched)
		st := a.next()
		if want := []int{2, 3, 3}[i]; st.num("plugin")%10 != want || st["pid"] != first["pid"] {
			t.Errorf("after the save of %s, want %d: %v", c.file, want, st)
		}
		a.loads(false)
	}
	a.want(a.loadsPatched("common_name()", "plugin_tick"), "plugin", "9013", "pcommon", "plugin-v2", "extra", "1")

	a.loads(false)
	a.stalls("main.cpp", "int extra() { return 1; }", "int extra() { return 2; }")
	a.want(a.loads(true), "plugin", "9013", "pcommon", "plugin-v2", "extra", "1")
	from := len(a.snapshot(&a.log))
	a.rewrite("main.cpp", "int extra() { return 2; }", "int extra() { return 3; }")
	a.release()
	a.waitLogFrom(from, "patched extra()")
	a.want(a.next(), "extra", "3", "pcommon", "plugin-v2", "pid", first["pid"])
}

// TestPluginOfBrokenFile gets the last changes that compile.
func TestPluginOfBrokenFile(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.wrap(a.hold())
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	contains(t, a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + oops"), "compile error")
	a.touch("hold")
	from, t0 := len(a.snapshot(&a.log)), time.Now()
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012")
	a.waitLogFrom(from, "a library was loaded without the latest changes")
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("the program waited %v for a compile", d)
	}
	a.release()
	a.patched(a.edit("plugin.cpp", "counter * 10 + oops", "counter * 10 + 3"), "plugin_tick")
	if st := a.next(); st.num("plugin")%10 != 3 {
		t.Errorf("the fix has no effect: %v", st)
	}
}

// TestPluginOfNewFile loads a library that wasn't there when the program
// started, so none of its files are compiled. It lacks nothing.
func TestPluginOfNewFile(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.sh("mv", library("plugin"), "later")
	a.wrap(a.hold())
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.sh("mv", "later", library("plugin"))
	a.calls()
	a.touch("hold")
	from, t0 := len(a.snapshot(&a.log)), time.Now()
	a.want(a.loads(true), "plugin", "9011")
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("the program waited %v for a compile that brings nothing", d)
	}
	a.poll("the compile", func() bool { return len(a.called()) > 0 })
	a.release()
	a.patched(a.edit("engine.cpp", "side * side + 1", "side * side + 2"), "Square::area() const")
	a.patched(a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2"), "plugin_tick")
	if st := a.next(); st.num("plugin")%10 != 2 {
		t.Errorf("the plugin wasn't patched: %v", st)
	}
	for _, l := range a.snapshot(&a.log)[from:] {
		if strings.Contains(l, "loaded") {
			t.Errorf("hotcraft said %q", l)
		}
	}
}

// TestPluginAfterRestart loads a library that the build left as it was, while
// hcc still compiles a file for the first time.
func TestPluginAfterRestart(t *testing.T) {
	t.Parallel()
	for _, in := range []time.Duration{time.Second, 6 * time.Second} {
		t.Run(in.String(), func(t *testing.T) {
			t.Parallel()
			a := buildLibs(t)
			a.wrap(`case "$*" in *unrelated.cpp*) [ ! -e '` + a.dir + `/bad' ] || { echo 'not today' >&2; exit 1; }; ` + a.hold() + `;; esac`)
			a.write("part.sh", "set -e\ncd '"+a.dir+"'\n[ ! -e bad ] || { rm bad; touch hold; }\ncp -p "+library("plugin")+" old\nsh build.sh\nmv old "+library("plugin")+"\n")
			a.env = append(a.env, "HOTCRAFT_RESTART=build")
			a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/part.sh'"}, a.dir)
			first := a.next()
			a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
			a.touch("bad")
			contains(t, a.edit("unrelated.cpp", "int engine_tick() { return -1; }", "int engine_tick() { return -3; }"), "not today")
			a.restarted(first, "main.cpp", "static int counter = 0;", "static long counter = 0;")
			from := len(a.snapshot(&a.log))
			time.AfterFunc(in, a.release)
			st := a.loads(true)
			a.waitLogFrom(from, library("plugin")+" was loaded without the latest changes, which hcc is compiling")
			said := a.waitLogFrom(from, "loaded just now")
			a.patched(said, "plugin_tick")
			late := in > 5*time.Second
			if want := map[bool]string{false: "9012", true: "9011"}[late]; st["plugin"] != want || strings.Contains(said, "Until now, it ran its old code") != late {
				t.Errorf("the plugin began with %s, want %s, and hotcraft said %s", st["plugin"], want, said)
			}
			if st = a.next(); st.num("plugin")%10 != 2 {
				t.Errorf("the plugin wasn't patched: %v", st)
			}
		})
	}
}

// TestPluginNotServed stops hcc, so that the program goes on without it. Then
// the patch is one like any other, with hooks.
func TestPluginNotServed(t *testing.T) {
	t.Parallel()
	a := buildHeroes(t)
	a.remove("load")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.edit("plugin.cpp", "return state(); }", "const char *s = state(); return s; }")
	hooks := func(st state, of string) string { return strings.Split(st[of], ",")[2] }
	before := a.next()
	a.cmd.Process.Signal(syscall.SIGSTOP)
	a.touch("load")
	var st state
	a.poll("the plugin", func() bool { st = a.next(); return st["plugin"] != "" })
	from := len(a.snapshot(&a.log))
	a.cmd.Process.Signal(syscall.SIGCONT)
	contains(t, a.waitLogFrom(from, "loaded just now"), "Until now, it ran its old code")
	if st = a.next(); hooks(st, "plugin") != "1" || hooks(st, "app") == hooks(before, "app") {
		t.Errorf("no hooks ran: %v, before %v", st, before)
	}
	a.want(st, "pid", before["pid"], "torn", "0")
}

func TestLibraryAlone(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	if err := a.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	a.want(a.loads(true), "plugin", "9011")
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("the program waited %v for hotcraft", d)
	}
}

func TestSharedSource(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.loads(true)
	a.patched(a.edit("common.cpp", `WHERE "-v1"`, `WHERE "-v2"`), "common_name()")
	a.want(a.next(), "common", "app-v2/engine-v2", "pcommon", "plugin-v2")
	a.loads(false)
	a.patched(a.edit("common.cpp", `WHERE "-v2"`, `WHERE "-v3"`), "common_name()")
	a.want(a.next(), "common", "app-v3/engine-v3")
	a.want(a.loadsPatched("common_name()"), "pcommon", "plugin-v3")
}

func TestLibraryRefused(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	for _, c := range []struct{ file, old, new, why string }{
		{"shared.h", "int side = 3;", "long side = 3;", "the layout of Shape changed"},
		{"engine.cpp", "int area() const override {", "virtual int more() { return 1; }\n\tint area() const override {", "the virtual functions of a class changed"},
		{"engine.cpp", "int engine_total = 1000;", "int engine_total = (int)std::string(\"1000\").size();", "runs at startup"},
	} {
		if said := a.edit(c.file, c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
			t.Errorf("%s: want %q, got %s", c.new, c.why, said)
		}
		a.edit(c.file, c.new, c.old)
	}
	if runtime.GOOS == "linux" {
		if said := a.edit("engine.cpp", "int engine_scaled() {", "int extra() { return 3; }\n\nint engine_scaled() {"); !strings.Contains(said, "not patched") || !strings.Contains(said, "app has one too") {
			t.Errorf("a new function that the program has too: %s", said)
		}
		a.edit("engine.cpp", "int extra() { return 3; }\n\nint engine_scaled() {", "int engine_scaled() {")
	}
	if said := a.edit("shared.h", "int size;", "long size;"); strings.Contains(said, "✓") {
		t.Errorf("only the plugin has a Part: %s", said)
	}
	a.want(a.loads(true), "part", "4")
	if said := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(said, "the layout of Part changed") {
		a.waitLog("the layout of Part changed")
	}
	a.edit("shared.h", "long size;", "int size;")
	a.patched(a.edit("plugin.cpp", "return part.size;", "return part.size + 1;"), "plugin_part")
	a.want(a.next(), "part", "5")

	said := a.edit("unrelated.cpp", "int engine_tick() { return -1; }", "int engine_tick() { return -2; }", `plugin_tick() { return -1; }`, `plugin_tick() { return -2; }`)
	if !strings.Contains(said, "not in the running program now: unrelated.cpp") || strings.Contains(said, "patched") {
		t.Errorf("a file of another library: %s", said)
	}
}

func TestLibraryOutdated(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.rewrite("engine.cpp", "counter * 1", "counter * 2")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"), a.dir)
	a.waitLog("engine.cpp was changed after " + library("engine") + " was built")
	if said := a.edit("engine.cpp", "side * side", "side * side + 1"); !strings.Contains(said, "not patched") || !strings.Contains(said, "engine.cpp was changed after") {
		t.Errorf("an outdated library: %s", said)
	}
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { return 1; }"), "extra()")
	a.want(a.next(), "extra", "1", "area", "9")
}

func TestLibraryRestartOnDemand(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.restart()
	a.want(a.next(), "area", "10")
	a.patched(a.edit("main.cpp", "return 0; }", "return 1; }"), "extra()")
	a.want(a.next(), "area", "10", "extra", "1")
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012")
	a.patched(a.edit("shared.h", "x * 1", "x * 3"), "scale(int)")
	a.patched(a.edit("common.cpp", `WHERE "-v1"`, `WHERE "-v2"`), "common_name()")
	a.loads(false)
	a.restart()
	a.want(a.next(), "area", "10", "extra", "1", "scaled", "21/21", "common", "app-v2/engine-v2")
	a.patched(a.edit("engine.cpp", "side * side + 1", "side * side + 2"), "Square::area() const")
	a.patched(a.edit("shared.h", "x * 3", "x * 1"), "scale(int)")
	st := a.next()
	a.want(st, "area", "11", "scaled", "7/7")

	a.edit("engine.cpp", "static int counter = 500;", "static int counter = 5;")
	a.notRestarted(library("engine") + " has the old initial value of counter")
	a.want(a.next(), "pid", st["pid"], "area", "11")
}

// What a library runs while it is loaded can't have the changes.
func TestLibraryRestartStartup(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.rewrite("engine.cpp", "int engine_press()", "static int began = engine_total_seen();\nint engine_press()")
	a.sh("sh", "build.sh")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.patched(a.edit("engine.cpp", "engine_total * 1", "engine_total * 2"), "engine_total_seen()")
	a.notRestarted(library("engine") + " runs code while it is loaded")
	a.want(a.next(), "pid", first["pid"])
	a.patched(a.edit("engine.cpp", "engine_total * 2", "engine_total * 1"), "engine_total_seen()")
	a.restart()
	if now := a.next(); now["pid"] == first["pid"] {
		t.Error("the program didn't start again")
	}
}

// The program that loads the libraries is somebody else's.
func TestLibraryOfOtherProgram(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	p := filepath.Join(a.dir, "compile_commands.json")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var all, own []map[string]any
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if !strings.Contains(fmt.Sprint(e["arguments"]), "app.dir/") {
			own = append(own, e)
		}
	}
	b, _ = json.Marshal(own)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		a.sh("strip", "app")
	}
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	if runtime.GOOS == "linux" {
		a.waitLog("app doesn't say what it was built from, so only edits of its libraries go live")
	}
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012", "area", "10")
	a.patched(a.edit("common.cpp", `WHERE "-v1"`, `WHERE "-v2"`), "common_name()")
	a.want(a.next(), "common", "app-v1/engine-v2", "pcommon", "plugin-v2")
}

func startHeroes(t *testing.T) *app {
	t.Helper()
	a := buildHeroes(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	return a
}

func buildHeroes(t *testing.T) *app {
	t.Helper()
	include, err := filepath.Abs("../include")
	if err != nil {
		t.Fatal(err)
	}
	a := buildTargets(t, "heroes", []string{"-I" + include, `-DPLUGIN="` + library("plugin") + `"`},
		target{library("engine"), []string{"engine.cpp"}, []string{"-fPIC"}, nil},
		target{library("tools"), []string{"tools.cpp"}, []string{"-fPIC"}, nil},
		target{library("plugin"), []string{"plugin.cpp"}, []string{"-fPIC", "-fvisibility=hidden", "-fvisibility-inlines-hidden"}, nil},
		target{"app", []string{"main.cpp"}, nil, []string{"-lengine", "-ltools"}})
	a.touch("load")
	return a
}

// TestLibraryHooks has the call of hotcraft_frame() in a library, and hooks of
// the same name in the program and in three libraries.
func TestLibraryHooks(t *testing.T) {
	t.Parallel()
	a := startHeroes(t)
	// heroes checks lives, x, the number of patches, the size and the power.
	heroes := func(hooks int, more string, in ...string) state {
		t.Helper()
		st := a.next()
		for _, m := range in {
			if want := fmt.Sprintf("3,%s,%d,%s", st["tick"], hooks, more); st[m] != want {
				t.Errorf("the hero of %s is %s, want %s", m, st[m], want)
			}
		}
		a.want(st, "torn", "0")
		return st
	}
	first := heroes(0, "16,5", "app", "engine", "tools", "plugin")
	for i := 1; i < 6; i++ {
		a.patched(a.edit("shared.h", fmt.Sprintf("pace() { return %d;", i), fmt.Sprintf("pace() { return %d;", i+1)), "pace()")
	}
	a.want(heroes(5, "16,5", "app", "engine", "tools", "plugin"), "pace", "6")

	if runtime.GOOS == "linux" && a.signals() {
		a.refused(a.edit("shared.h", "// NEW", "long hats[2] = {4, 5};"), "the stacks of the threads can't be read")
		heroes(5, "16,5", "app", "engine", "tools", "plugin")
		return
	}
	said := a.edit("shared.h", "// NEW", "long hats[2] = {4, 5};")
	a.patched(said, "state()", "*")
	if !strings.Contains(said, "carries over Hero; new memory for hero") {
		t.Errorf("nothing about the new memory: %s", said)
	}
	heroes(6, "32,5", "app", "engine", "tools", "plugin")
	a.patched(a.edit("shared.h", "virtual int power()", "virtual int speed() { return 9; }\n\tvirtual int power()"), "*")
	heroes(7, "32,5", "app", "engine", "tools", "plugin")
	a.patched(a.edit("shared.h", "h->power()", "h->power() * 10 + h->speed()"), "power(Hero*)")
	heroes(8, "32,59", "app", "engine", "tools", "plugin")

	a.remove("load")
	a.poll("the plugin to go", func() bool { return a.next()["plugin"] == "" })
	a.patched(a.edit("shared.h", "* 10 +", "* 100 +"), "power(Hero*)")
	from := len(a.snapshot(&a.log))
	a.touch("load")
	a.waitLogFrom(from, "the layout of Hero changed")
	a.want(heroes(9, "32,509", "app", "engine", "tools"), "pid", first["pid"])
	a.touch("quit")
	a.ends(0)
	// The plugin that wasn't patched has the only hero that is still destroyed.
	if n := strings.Count(strings.Join(a.snapshot(&a.out), "\n"), "destroyed"); n != 1 {
		t.Errorf("%d heroes were destroyed", n)
	}
}

// The hooks after a patch run in every library although hotcraft is killed
// while one of them runs.
func TestLibraryHooksKilled(t *testing.T) {
	t.Parallel()
	a := startHeroes(t)
	hang, running := filepath.Join(a.dir, "hang"), filepath.Join(a.dir, "running")
	a.patched(a.edit("shared.h", "#include <cstdio>", "#include <cstdio>\n#include <unistd.h>",
		"	hooks++;", fmt.Sprintf("	hooks++;\n	if (!access(%q, F_OK)) fclose(fopen(%q, \"w\"));\n	while (!access(%q, F_OK)) usleep(1000);", hang, running, hang)), "*")
	before := a.next()
	a.touch("hang")
	p := filepath.Join(a.dir, "shared.h")
	a.save(p, strings.Replace(a.text("shared.h"), "pace() { return 1;", "pace() { return 2;", 1))
	a.poll("the hook to run", func() bool { _, err := os.Stat(running); return err == nil })
	a.cmd.Process.Kill()
	from := len(a.snapshot(&a.out))
	os.Remove(hang)
	a.poll("the program to go on", func() bool { return len(a.snapshot(&a.out)) > from+2 })
	st := a.next()
	a.want(st, "pace", "2", "torn", "0")
	for _, m := range []string{"app", "engine", "tools", "plugin"} {
		was, now := strings.Split(before[m], ","), strings.Split(st[m], ",")
		if n, _ := strconv.Atoi(was[2]); now[2] != itoa(n+1) {
			t.Errorf("%s: %s, then %s", m, before[m], st[m])
		}
	}
}

func TestLibraryUnreadable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses the strip of Linux")
	}
	t.Parallel()
	a := buildLibs(t)
	a.sh("strip", library("plugin"))
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"), a.dir)
	a.waitLog("watching")
	a.loads(true)
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	said := a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	if !strings.Contains(said, "not patched") || !strings.Contains(said, "libplugin.so has the functions of plugin.cpp but not its name") {
		t.Errorf("a stripped library: %s", said)
	}

	b := startLibs(t)
	b.loads(true)
	b.sh("cp", "libplugin.so", "new")
	b.sh("mv", "new", "libplugin.so")
	said = b.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	if !strings.Contains(said, "not patched") || !strings.Contains(said, "libplugin.so was replaced after the program had loaded it") {
		t.Errorf("a replaced library: %s", said)
	}
	if st := b.next(); st.num("plugin")%10 != 1 {
		t.Errorf("the library was patched: %v", st)
	}
}

func TestLibraryRestart(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
	first := a.next()
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	second := a.restarted(first, "shared.h", "int side = 3;", "long side = 5;")
	a.want(second, "area", "26")
	a.want(a.loads(true), "plugin", "9012")
	a.patched(a.edit("engine.cpp", "side * side + 1", "side * side + 2"), "Square::area() const")
	a.patched(a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + 3"), "plugin_tick")
	third := a.next()
	a.want(third, "area", "27", "pid", second["pid"])
	if third.num("plugin")%10 != 3 {
		t.Errorf("the plugin wasn't patched: %v", third)
	}
}

// TestLibraryRan asks what runs, also in libraries.
func TestLibraryRan(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.loads(true)
	press := func(want string) {
		t.Helper()
		a.touch("press")
		a.poll("the press", func() bool { return a.next()["pressed"] == want })
	}
	r := a.ran()
	press("11")
	list, said := r.ends("\n")
	if want := fmt.Sprintf("engine.cpp:%d: engine_press()\nplugin.cpp:%d: plugin_press\n", a.where("engine.cpp", "int engine_press"), a.where("plugin.cpp", "int plugin_press")); list != want {
		t.Errorf("got\n%swant\n%s\n%s", list, want, said)
	}

	r = a.ran()
	a.patched(a.edit("engine.cpp", "return 1; }", "return 2; }"), "engine_press()")
	press("23")
	if list, said = r.ends("\n"); !strings.Contains(said, "a save ended it early") {
		t.Errorf("a save in the middle: %s\n%s", list, said)
	}
	r = a.ran()
	press("35")
	if list, said = r.ends("\n"); strings.Count(list, "press") != 2 {
		t.Errorf("after a patch:\n%s\n%s", list, said)
	}

	a.loads(false)
	r = a.ran()
	a.loads(true)
	press("47")
	if list, said = r.ends("\n"); !strings.Contains(list, "engine_press()") || strings.Contains(list, "plugin_press") || !strings.Contains(said, "loaded meanwhile, so what ran in them isn't listed: "+library("plugin")) {
		t.Errorf("a library that came later: %s\n%s", list, said)
	}
	a.touch("stop")
	a.ends(0)
}

// TestLibraryRooms makes functions so large, and the memory for them so small,
// that each library needs more of it again and again.
func TestLibraryRooms(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.env = append(a.env, "HOTCRAFT_POOL=2097152")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	before := a.next()
	const large = `__asm__(".rept 60000\n nop\n nop\n nop\n nop\n .endr"); `
	warnings := func(name string) int {
		return strings.Count(strings.Join(a.snapshot(&a.log), "\n"), "the memory for new code of "+library(name)+" is ")
	}

	a.patched(a.edit("engine.cpp", "{ return scale(7); }", "{ "+large+"return scale(7) + 0; }"), "engine_scaled()")
	press := func(presses int) {
		t.Helper()
		r := a.ran()
		a.touch("press")
		a.poll("the press", func() bool { return a.next()["pressed"] == itoa(presses) })
		if list, said := r.ends("\n"); !strings.Contains(list, "engine_press()") || strings.Count(list, "\n") != 1 {
			t.Errorf("got\n%s%s", list, said)
		}
	}
	press(1)
	for n := 1; n <= 10; n++ {
		a.patched(a.edit("engine.cpp", fmt.Sprintf("scale(7) + %d;", n-1), fmt.Sprintf("scale(7) + %d;", n)), "engine_scaled()")
		a.want(a.next(), "scaled", "7/"+itoa(7+n))
	}
	press(2)
	if n := warnings("engine"); n < 2 {
		t.Errorf("%d warnings", n)
	}
	a.patched(a.edit("engine.cpp", `runtime_error("odd")`, `out_of_range("oddly")`), "engine_risky(int)")
	a.patched(a.edit("engine.cpp", "return scale(7) + 10;", "return scale(7) + 11;", ".size() * 10;", ".size() * 100;"), "engine_scaled()", "engine_guarded(int)")
	a.want(a.next(), "scaled", "7/18", "risky", "-2/2", "guarded", "-500")

	a.loads(true)
	a.patched(a.edit("plugin.cpp", "\tcounter++;", "\t"+large+"counter++;", "counter * 10 + 1", "counter * 10 + 0"), "plugin_tick")
	for n := 1; n <= 5; n++ {
		a.patched(a.edit("plugin.cpp", fmt.Sprintf("counter * 10 + %d;", n-1), fmt.Sprintf("counter * 10 + %d;", n)), "plugin_tick")
	}
	if n := a.next().num("plugin"); n%10 != 5 || warnings("plugin") == 0 {
		t.Errorf("the plugin says %d, after %d warnings", n, warnings("plugin"))
	}
	a.says("status", "memory for patches: 0.0 of 1 MiB for code", "memory for patches in "+library("engine")+": ", "memory for patches in "+library("plugin")+": ")
	a.loads(false)
	a.patched(a.edit("engine.cpp", "scale(7) + 11;", "scale(7) + 12;"), "engine_scaled()")
	a.says("status", "memory for patches in "+library("engine")+": ", "memory for patches in closed libraries: ")
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9015", "spoiled", "0", "scaled", "7/19", "pid", before["pid"])
	a.touch("stop")
	a.ends(0)
}

// startMake has no compile_commands.json.
func startMake(t *testing.T) *app {
	t.Helper()
	a := project(t, "libs")
	shared, rpath := "-shared -o $@", "-Wl,-rpath,'$$ORIGIN'"
	if runtime.GOOS == "darwin" {
		shared, rpath = "-dynamiclib -install_name @rpath/$@ -o $@", "-Wl,-rpath,@executable_path"
	}
	a.write("Makefile", strings.NewReplacer("ENGINE", library("engine"), "PLUGIN", library("plugin"), "SHARED", shared, "RPATH", rpath).Replace(`
CXXFLAGS = -g -O0 -std=c++17 -fPIC -pthread
all: app PLUGIN
app: main.o app-common.o ENGINE
	$(CXX) $(CXXFLAGS) -o $@ main.o app-common.o -L. -lengine -ldl RPATH
ENGINE: engine.o engine-common.o
	$(CXX) $(CXXFLAGS) SHARED engine.o engine-common.o RPATH
PLUGIN: plugin.o plugin-common.o ENGINE
	$(CXX) $(CXXFLAGS) SHARED plugin.o plugin-common.o -L. -lengine RPATH
%-common.o: common.cpp shared.h
	$(CXX) $(CXXFLAGS) -DWHERE='"$*"' -c common.cpp -o $@
%.o: %.cpp shared.h
	$(CXX) $(CXXFLAGS) -c $< -o $@
	@[ ! -e meanwhile ] || sh meanwhile $@
`))
	a.done = make(chan error, 1)
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "make"}, "./app", a.dir)
	a.mode = ""
	a.waitLog("watching")
	return a
}

// These get their old time back too, so make would leave it at the old objects.
func TestOldFilesBack(t *testing.T) {
	t.Parallel()
	a := startMake(t)
	first := a.next()
	for _, f := range []string{"engine", "plugin", "shared"} {
		a.sh("sh", "-c", "cp -p "+f+".[ch]* "+f+".bak")
	}
	back := func(f string) string {
		return a.hears(func() { a.sh("mv", strings.TrimSuffix(f, filepath.Ext(f))+".bak", f) })
	}
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	second := a.restarted(first, "shared.h", "int side = 3;", "long side = 5;")
	a.want(second, "area", "26")

	a.patched(back("engine.cpp"), "Square::area() const")
	back("plugin.cpp")
	a.want(a.loadsPatched("plugin_tick"), "area", "25", "plugin", "9011", "pid", second["pid"])
	a.restart()
	now := func(area string) {
		t.Helper()
		st := a.loads(true)
		if a.want(st, "area", area); st.num("plugin")%10 != 1 {
			t.Errorf("not the old plugin: %v", st)
		}
	}
	now("25")

	from := len(a.snapshot(&a.log))
	contains(t, back("shared.h"), "a restart is needed")
	a.waitLogFrom(from, "● restarted")
	now("9")
}

// cp -a gives a copy of a project new files with their old times, but the same
// text.
func TestCopiedProject(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.sh("sh", "-c", "sleep 0.1; for f in *.cpp *.c *.h; do cp -p $f $f.new; mv $f.new $f; done")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.patched(a.edit("util.c", `"c1"`, `"c2"`), "c_name")
	a.want(a.next(), "label", "v2")
}

// In each of two builds, a library's source is saved just before its object
// file is written.
func TestLibrarySavedInEachBuild(t *testing.T) {
	t.Parallel()
	a := startMake(t)
	first := a.next()
	a.touch("save1")
	a.touch("save2")
	a.write("meanwhile", `[ $1 = engine.o ] || exit 0
for s in save1 save2; do
	[ -e $s ] || continue
	rm $s
	sleep 0.1
	sed 's/side \* side/side * side + 1/' engine.cpp > new
	mv new engine.cpp
	sleep 0.1
	touch $1
	exit 0
done
`)
	a.restarted(first, "shared.h", "int side = 3;", "long side = 5;")
	a.poll("both saves", func() bool { return a.next()["area"] == "27" })
}

func TestLibraryMakefile(t *testing.T) {
	t.Parallel()
	a := startMake(t)
	first := a.next()
	a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { return 1; }"), "extra()")
	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012", "area", "10", "extra", "1")
	a.patched(a.edit("common.cpp", `WHERE "-v1"`, `WHERE "-v2"`), "common_name()")
	a.want(a.next(), "common", "app-v2/engine-v2", "pcommon", "plugin-v2", "pid", first["pid"])
	a.silent()
	second := a.restarted(first, "shared.h", "int side = 3;", "long side = 5;")
	a.want(second, "area", "26", "common", "app-v2/engine-v2")
	a.patched(a.edit("engine.cpp", "side * side + 1", "side * side + 2"), "Square::area() const")
	a.want(a.next(), "area", "27", "pid", second["pid"])
	a.silent()
}

func optimisedLibs(t *testing.T) *app {
	t.Helper()
	a := buildLibsWith(t, "-O2")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	return a
}

// TestLibraryOptimised has a program at -O2 with libraries at -O2.
func TestLibraryOptimised(t *testing.T) {
	t.Parallel()
	a := optimisedLibs(t)
	a.loads(true)
	a.patched(a.edit("engine.cpp", "counter * 1", "counter * 1 + 100000"), "engine_tick()")
	st := a.next()
	a.want(st, "engine", itoa(100500+st.num("tick")))
	a.patched(a.edit("engine.cpp", `runtime_error("odd")`, `out_of_range("oddly")`), "engine_risky(int)")
	a.want(a.next(), "risky", "-2/2", "guarded", "-50")
	a.patched(a.edit("common.cpp", `WHERE "-v1"`, `WHERE "-v2"`), "common_name()")
	a.want(a.next(), "common", "app-v2/engine-v2", "pcommon", "plugin-v2")
	if said := a.edit("shared.h", "x * 1", "x * 3"); !strings.Contains(said, "↻") {
		t.Errorf("main() has a copy of scale(): %s", said)
	}
	a.want(a.next(), "scaled", "7/7", "prisky", "-2/7")
	a.edit("shared.h", "x * 3", "x * 1")

	a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2")
	a.loads(false)
	a.want(a.loadsPatched("common_name()", "plugin_tick"), "plugin", "9012", "pcommon", "plugin-v2")
}

// TestLibraryDeoptimize switches files of a program and its libraries.
func TestLibraryDeoptimize(t *testing.T) {
	t.Parallel()
	a := optimisedLibs(t)
	a.notSwitched("deoptimize", "plugin.cpp", "hasn't loaded the library")
	a.loads(true)
	a.switched("deoptimize", "engine.cpp")
	a.patched(a.edit("engine.cpp", "counter * 1", "counter * 1 + 100000"), "engine_tick()")
	st := a.next()
	a.want(st, "engine", itoa(100500+st.num("tick")), "risky", "-1/2", "guarded", "-30")
	a.switched("optimize", "engine.cpp")
	st = a.next()
	a.want(st, "engine", itoa(100500+st.num("tick")), "risky", "-1/2", "guarded", "-30")

	a.switched("deoptimize", "common.cpp")
	a.patched(a.edit("common.cpp", `WHERE "-v1"`, `WHERE "-v2"`), "common_name()")
	a.want(a.next(), "common", "app-v2/engine-v2", "pcommon", "plugin-v2")

	a.loads(false)
	from := len(a.snapshot(&a.log))
	a.loads(true)
	a.waitLogFrom(from, "common.cpp ran without optimisation already when "+library("plugin")+" was loaded")
	if said := a.edit("common.cpp", `WHERE "-v2"`, `WHERE "-v3"`); !strings.Contains(said, "↻") {
		t.Errorf("the plugin can't have the new code: %s", said)
	}
	a.want(a.next(), "common", "app-v2/engine-v2", "pcommon", "plugin-v1")
	a.edit("common.cpp", `WHERE "-v3"`, `WHERE "-v2"`)
	a.switched("optimize", "common.cpp")
	a.want(a.next(), "common", "app-v2/engine-v2", "pcommon", "plugin-v1")
	a.loads(false)
	a.patched(a.edit("common.cpp", `WHERE "-v2"`, `WHERE "-v4"`), "common_name()")
	a.want(a.next(), "common", "app-v4/engine-v4")
}

// TestLibraryDebugger has breakpoints in two libraries, before and after a patch.
func TestLibraryDebugger(t *testing.T) {
	eachDebugger(t, func(t *testing.T, name string) {
		a := startLibs(t)
		a.loads(true)
		d := a.debug(name)
		for _, f := range []string{"engine_tick", "plugin_tick"} {
			d.breakIn(f)
			d.want(d.do("continue"), f)
			d.ignore()
		}
		var said string
		d.run(func() {
			a.editBeside("engine.cpp", "counter * 1", "counter * 1 + 100000")
			said = a.editBeside("plugin.cpp", "counter * 10 + 1", "own_tls * 0 + counter * 10 + 2")
			a.poll("both edits", func() bool { st := a.next(); return st.num("engine") > 100000 && st.num("plugin")%10 == 2 })
		})
		a.patched(said, "plugin_tick")
		d.deleteAll()
		for file, text := range map[string]string{"engine.cpp": "counter * 1 + 100000", "plugin.cpp": "counter * 10 + 2"} {
			at := a.line(file, text)
			d.breakAt(file, at)
			d.want(d.do("continue"), fmt.Sprintf("%s:%d", file, at))
			d.want(d.do("bt"), strings.TrimSuffix(file, ".cpp")+"_tick", "main.cpp")
			if n := d.print("counter"); n < 500 {
				t.Errorf("counter is %d", n)
			}
			d.want(d.do("finish"), "main")
			d.deleteAll()
		}
		d.detach()
		a.next()
	})
}

// defines gives a source of the project other options, but builds nothing.
func (a *app) defines(name string, options ...string) {
	a.t.Helper()
	a.commands(func(db []command) []command {
		for i, c := range db {
			if filepath.Base(c.File) == name {
				n := slices.Index(c.Arguments, "-c")
				db[i].Arguments = slices.Concat(slices.DeleteFunc(slices.Clone(c.Arguments[:n]), func(o string) bool { return strings.HasPrefix(o, "-DMORE") }), options, c.Arguments[n:])
			}
		}
		return db
	})
}

const more = "#ifndef MORE\n#define MORE 0\n#endif\n"

// A restart without a build starts the old libraries, and takes changed options
// along like any other change.
func TestLibraryOptionsRestart(t *testing.T) {
	t.Parallel()
	for _, build := range []bool{false, true} {
		a := buildLibs(t)
		a.rewrite("engine.cpp", "struct Square", more+"struct Square")
		a.rewrite("engine.cpp", "side * side", "side * side + MORE")
		a.rewrite("plugin.cpp", "extern \"C\" int plugin_part", more+"extern \"C\" int plugin_part")
		a.rewrite("plugin.cpp", "return part.size", "return part.size + MORE")
		a.sh("sh", "build.sh")
		var flags []string
		if build { // it only works once
			a.touch("building")
			flags = []string{"-build", "[ -e '" + a.dir + "/building' ]"}
		}
		a.start(os.Getenv("HOTCRAFT_FAST"), flags, a.dir)
		if build {
			a.remove("building")
		}
		a.want(a.loads(true), "part", "4", "area", "9")
		a.patched(a.hears(func() { a.defines("engine.cpp", "-DMORE=2") }), "Square::area() const")
		a.patched(a.hears(func() { a.defines("plugin.cpp", "-DMORE=30") }), "plugin_part")
		a.want(a.next(), "area", "11", "part", "34")
		a.loads(false)
		a.restart()
		a.want(a.next(), "area", "11")
		a.want(a.loadsPatched("plugin_part"), "part", "34")
		a.patched(a.edit("engine.cpp", "side * side + MORE", "side * side + MORE + 100"), "Square::area() const")
		a.restart()
		a.want(a.loads(true), "area", "111", "part", "34")
		a.patched(a.hears(func() { a.defines("engine.cpp") }), "Square::area() const")
		a.want(a.next(), "area", "109")
		a.restart()
		a.want(a.next(), "area", "109")
	}
}

// Such a library has code that hcc doesn't know, so it can't get the change.
func TestLibraryOptionsUnsure(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.rewrite("engine.cpp", "struct Square", more+"struct Square")
	a.rewrite("engine.cpp", "side * side", "side * side + MORE")
	a.sh("sh", "build.sh")
	a.defines("engine.cpp", "-DMORE=1")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.want(a.next(), "area", "9")
	a.restart()
	a.refused(a.hears(func() { a.defines("engine.cpp", "-DMORE=2") }), "isn't what the command for engine.cpp in compile_commands.json gives")
	a.want(a.next(), "area", "9")
	a.notRestarted("the compiler options of engine.cpp changed after " + library("engine") + " was built")
}

// The same, when only a file that the command names has changed.
func TestLibraryOptionFileRestart(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.rewrite("engine.cpp", "side * side", "side * side + MORE")
	a.write("engine.txt", "-DMORE=1")
	a.defines("engine.cpp", "@engine.txt")
	a.put("build.sh", strings.ReplaceAll(a.text("build.sh"), "'engine.cpp'", "'@engine.txt' 'engine.cpp'"))
	a.sh("sh", "build.sh")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.want(a.next(), "area", "10")
	a.patched(a.hears(func() { a.write("engine.txt", "-DMORE=2") }), "Square::area() const")
	a.restart()
	a.want(a.next(), "area", "11")
	a.write("engine.txt", "-DMORE=3")
	a.restart()
	a.want(a.next(), "area", "12")
}

// renames gives a source of the libraries another name, also in the build.
func (a *app) renames(from, to string) {
	a.t.Helper()
	a.write(to, a.text(from))
	a.remove(from)
	a.put("build.sh", strings.ReplaceAll(a.text("build.sh"), from, to))
	p := filepath.Join(a.dir, "compile_commands.json")
	a.save(p, strings.ReplaceAll(a.text("compile_commands.json"), from, to))
}

// Only a build can put the new file into the library.
func TestLibraryRenamed(t *testing.T) {
	t.Parallel()
	why := "engine.cpp is gone, and " + library("engine") + " still has its old code"
	t.Run("build", func(t *testing.T) {
		t.Parallel()
		a := buildLibs(t)
		a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
		first := a.next()
		from := a.settled()
		a.renames("engine.cpp", "motor.cpp")
		a.rewrite("shared.h", "x * 1", "x * 3")
		a.waitLogFrom(from, why)
		a.waitLogFrom(from, "● restarted")
		second := a.next()
		a.want(second, "scaled", "21/21")
		if second["pid"] == first["pid"] {
			t.Error("still the old process")
		}
		a.patched(a.edit("motor.cpp", "side * side", "side * side + 1"), "Square::area() const")
		a.want(a.next(), "area", "10", "pid", second["pid"])
	})
	t.Run("no build", func(t *testing.T) {
		t.Parallel()
		a := startLibs(t)
		from := a.settled()
		a.renames("engine.cpp", "motor.cpp")
		a.rewrite("shared.h", "x * 1", "x * 3")
		a.waitLogFrom(from, why)
		a.waitLogFrom(from, "not patched, a restart is needed: build the program, then type hcc restart")
		a.want(a.next(), "scaled", "7/7")
		contains(t, a.notRestarted(why), "build the program again")
		a.sh("sh", "build.sh")
		a.restart()
		a.want(a.next(), "scaled", "21/21")
	})
	t.Run("nothing else", func(t *testing.T) {
		t.Parallel()
		a := startLibs(t)
		a.hears(func() { a.renames("engine.cpp", "motor.cpp") })
		a.notRestarted(why)
		a.renames("motor.cpp", "engine.cpp")
		a.restart()
		a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
		a.want(a.next(), "area", "10")
	})
}

func buildPart(t *testing.T) *app {
	t.Helper()
	return buildTargets(t, "part", nil,
		target{library("part"), []string{"f.cpp", "g.cpp"}, []string{"-fPIC"}, nil},
		target{"app", []string{"main.cpp"}, nil, nil})
}

// A function of a library goes to a file that no library has yet.
func TestLibraryFunctionInNewFile(t *testing.T) {
	t.Parallel()
	const all = "int all() { return 0; }\n"
	for _, builds := range []bool{false, true} {
		t.Run(fmt.Sprintf("build %v", builds), func(t *testing.T) {
			t.Parallel()
			a := buildPart(t)
			var flags []string
			if builds {
				flags = []string{"-build", "sh '" + a.dir + "/build.sh'"}
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), flags, filepath.Join(a.dir, library("part")))
			first := a.next()
			a.write("new.cpp", all)
			dir := library("part") + ".dir/"
			script := a.read("build.sh")
			lines := strings.Split(script, "\n")
			i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "'g.cpp'") })
			lines = slices.Insert(lines, i+1, strings.ReplaceAll(lines[i], "g.cpp", "new.cpp"))
			script = strings.Replace(strings.Join(lines, "\n"), "'"+dir+"g.cpp.o' '-L.'", "'"+dir+"g.cpp.o' '"+dir+"new.cpp.o' '-L.'", 1)
			if err := os.WriteFile(filepath.Join(a.dir, "build.sh"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			a.hears(func() {
				a.commands(func(db []command) []command {
					more := db[1]
					more.File, more.Arguments = filepath.Join(a.dir, "new.cpp"), slices.Clone(more.Arguments)
					for i, o := range more.Arguments {
						more.Arguments[i] = strings.Replace(o, "g.cpp", "new.cpp", 1)
					}
					return append(db, more)
				})
			})
			said := a.both(map[string]string{"new.cpp": all + "int g() { return 2; }\n", "g.cpp": "int more() { return 0; }\n", "f.cpp": a.read("f.cpp", "1000", "2000")})
			contains(t, said, "a restart is needed", "g() is in new.cpp now, and only a build can add a file to a library")
			if !builds {
				a.want(a.next(), "f", "1001", "pid", first["pid"])
				a.patched(a.both(map[string]string{"new.cpp": all, "g.cpp": "int g() { return 3; }\nint more() { return 0; }\n"}), "*")
				a.want(a.next(), "f", "2003", "pid", first["pid"])
				return
			}
			a.poll("the new program", func() bool { return a.next()["f"] == "2002" })
			a.patched(a.edit("new.cpp", "return 2;", "return 4;"), "g()")
			a.want(a.next(), "f", "2004")
		})
	}
}

func TestPluginSourceRenamed(t *testing.T) {
	t.Parallel()
	const why = "g() is in new.cpp now, and only a build can add a file to a library"
	for _, c := range []struct {
		name                 string
		before, apart, build bool
	}{{"first save", false, false, false}, {"later", true, false, false}, {"edited later", true, true, false}, {"built", false, false, true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := buildPart(t)
			var flags []string
			if c.build {
				flags = []string{"-build", "sh '" + a.dir + "/build.sh'"}
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), flags, filepath.Join(a.dir, library("part")))
			a.next()
			if c.before {
				a.patched(a.edit("g.cpp", "return 1;", "return 5;"), "g()")
			}
			edited := func() { a.write("new.cpp", "int g() { return 7; }\nint more() { return 0; }\n") }
			said := a.hears(func() {
				a.cmd.Process.Signal(syscall.SIGSTOP)
				defer a.cmd.Process.Signal(syscall.SIGCONT)
				if a.renames("g.cpp", "new.cpp"); !c.apart {
					edited()
				}
			})
			if c.apart {
				said = a.hears(edited)
			}
			contains(t, said, "a restart is needed", why)
			if c.build {
				a.poll("the new program", func() bool { return a.next()["f"] == "1007" })
			}
		})
	}
}

// The first save takes everything that a library had of a file out of that.
func TestPluginFileEmptiedFirst(t *testing.T) {
	t.Parallel()
	const more, other = "int g() { return 1; }\nint more() { return 0; }\n", "int other() { return 0; }\n"
	count := func(base string) string {
		return "static int n = 100;\nextern \"C\" int f() { return " + base + " + ++n; }\n"
	}
	for _, gone := range []bool{false, true} {
		t.Run(fmt.Sprintf("gone %v", gone), func(t *testing.T) {
			t.Parallel()
			a := buildPart(t)
			a.write("f.cpp", count("1000"))
			if out, err := exec.Command("sh", filepath.Join(a.dir, "build.sh")).CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, filepath.Join(a.dir, library("part")))
			a.waitLogNote("compiled every file once")
			a.poll("a higher count", func() bool { return a.next().num("f") >= 1200 })
			if gone {
				contains(t, a.hears(func() {
					a.cmd.Process.Signal(syscall.SIGSTOP)
					defer a.cmd.Process.Signal(syscall.SIGCONT)
					a.write("g.cpp", more+count("2000"))
					a.remove("f.cpp")
					a.commands(func(db []command) []command {
						return slices.DeleteFunc(db, func(c command) bool { return filepath.Base(c.File) == "f.cpp" })
					})
				}), "a restart is needed", "f.cpp is gone, and "+library("part")+" still has its old code")
				if n := a.next().num("f"); n < 1200 || n >= 2000 {
					t.Errorf("f is %d now", n)
				}
				return
			}
			a.patched(a.both(map[string]string{"f.cpp": other, "g.cpp": more + count("2000")}), "f")
			if n := a.next().num("f"); n < 2200 {
				t.Errorf("the count began again: f is %d", n)
			}
		})
	}
}

// numbers edits f.cpp until it has the number to.
func (a *app) numbers(from, to int) {
	a.t.Helper()
	for i := from; i < to; i++ {
		a.patched(a.edit("f.cpp", itoa(i)+" + g()", itoa(i+1)+" + g()"), "f")
	}
}

// Other options, more saves than hcc keeps results of, and a restart: the library still
// has the options of the build.
func TestPluginOptionsAndManySaves(t *testing.T) {
	t.Parallel()
	a := buildPart(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, filepath.Join(a.dir, library("part")))
	first := a.next()
	a.hears(func() {
		a.commands(func(db []command) []command {
			db[0].Arguments = slices.Insert(db[0].Arguments, 1, "-DNOTHING=1")
			return db
		})
	})
	a.numbers(1000, 1010)
	a.hcc("restart")
	a.poll("the new program", func() bool { st := a.next(); return st["pid"] != first["pid"] && st["f"] == "1011" })
	a.numbers(1010, 1011)
	a.want(a.next(), "f", "1012")
}

// A library that was built by hand between saves hcc doesn't remember: its edits are
// refused, and only a build helps.
func TestPluginBuiltBetweenSaves(t *testing.T) {
	t.Parallel()
	a := buildPart(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, filepath.Join(a.dir, library("part")))
	first := a.next()
	a.numbers(1000, 1002)
	for _, l := range strings.Split(a.read("build.sh"), "\n") {
		if strings.Contains(l, library("part")) && !strings.HasPrefix(l, "cd ") {
			a.sh("sh", "-c", l)
		}
	}
	a.numbers(1002, 1013)
	a.hcc("restart")
	a.poll("the new program", func() bool { st := a.next(); return st["pid"] != first["pid"] && st["f"] == "1014" })
	a.numbers(1013, 1014)
	a.want(a.next(), "f", "1015")
}

// It isn't clear which variable of g is which. In a library that was loaded just now they
// have no value to lose, unless code ran already.
func TestLibraryNothingToLose(t *testing.T) {
	t.Parallel()
	const g = "__attribute__((noinline)) int g(int i) {\n\tstatic int c = 100;\n\t{\n\t\tstatic int c = 5;\n\t\tc += i;\n\t}\n\treturn c += i;\n}\nextern \"C\" int f() { return 1000 + g(1); }\n"
	const early = "__attribute__((constructor)) static void early() { f(); }\n"
	for name, runs := range map[string]bool{"fresh": false, "a constructor ran": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildPart(t)
			text := g
			if runs {
				text += early
			}
			a.write("f.cpp", text)
			a.sh("sh", "build.sh")
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, filepath.Join(a.dir, library("part")))
			first := a.next()
			more := strings.NewReplacer("g(int i)", "g(int i, int j)", "return c += i", "return c += i * j", "1000 + g(1)", "2000 + g(1, 1)").Replace(text)
			said := a.both(map[string]string{"f.cpp": more})
			const why = "g(int)::c in f.cpp may be the new g(int, int)::c in f.cpp, and its value would be lost"
			contains(t, said, "a restart is needed", why)
			if strings.Count(said, why) != 1 {
				t.Errorf("not once: %s", said)
			}
			from := len(a.snapshot(&a.log))
			a.hcc("restart")
			if runs {
				a.waitLogFrom(from, "a library was loaded without the latest changes")
				a.poll("the reason", func() bool { return a.logged(why) == 2 })
				return
			}
			blind := false
			a.poll("the new code", func() bool {
				st := a.next()
				blind = a.logged("hcc can't see which functions are running") > 0
				return blind || st["pid"] != first["pid"] && st.num("f") >= 2100
			})
			if checkPtrace(t, blind); blind { // with signals
				return
			}
			if st := a.next(); st.num("f") != 2101+st.num("tick") {
				t.Errorf("not from the initial value on: %v", st)
			}
		})
	}
}
