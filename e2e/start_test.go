package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// wrap has hotcraft call the compilers through a script that counts the calls.
func (a *app) wrap(first string) {
	a.t.Helper()
	script := filepath.Join(a.dir, "wrapped.sh")
	text := "#!/bin/sh\necho \"$*\" >> '" + a.dir + "/calls'\n" + first + "\nexec \"$@\"\n"
	if err := os.WriteFile(script, []byte(text), 0o755); err != nil {
		a.t.Fatal(err)
	}
	a.commands(func(db []command) []command {
		for i := range db {
			db[i].Arguments = append([]string{script}, db[i].Arguments...)
		}
		return db
	})
}

func (a *app) calls() []string {
	defer os.Remove(filepath.Join(a.dir, "calls"))
	return a.called()
}

// called leaves the list: a call that comes meanwhile isn't lost.
func (a *app) called() (out []string) {
	b, _ := os.ReadFile(filepath.Join(a.dir, "calls"))
	for l := range strings.Lines(string(b)) {
		if l = strings.TrimSpace(l); !strings.HasSuffix(l, " --version") && !strings.HasSuffix(l, " -dM -E /dev/null") {
			out = append(out, l)
		}
	}
	return out
}

func (a *app) hold() string {
	return `case "$*" in *--version|*" -dM -E /dev/null") ;; *) while [ -e '` + a.dir + `/hold' ]; do sleep 0.02; done;; esac`
}

// stalled has the compilers wait until the first edit was made.
func (a *app) stalled() {
	a.t.Helper()
	a.touch("hold")
	a.wrap(a.hold())
}

func (a *app) release() { os.Remove(filepath.Join(a.dir, "hold")) }

// early saves before hotcraft has compiled anything.
func (a *app) early(file string, pairs ...string) string {
	a.t.Helper()
	if _, err := os.Stat(filepath.Join(a.dir, "hold")); err != nil {
		a.t.Fatal(err)
	}
	time.AfterFunc(500*time.Millisecond, a.release)
	return a.edit(file, pairs...)
}

func TestFastStart(t *testing.T) {
	const n = 200
	dir := tempDir(t)
	a := &app{t: t, dir: dir}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("shared.h", "#pragma once\nstatic inline int plus(int x) { return x + 0; }\n")
	text, sum := "#include <stdio.h>\n#include <unistd.h>\n", "0"
	const users = 10
	for i := range n {
		include, one := "", "1"
		if i < users {
			include, one = "#include \"shared.h\"\n", "plus(1)"
		}
		write(fmt.Sprintf("f%d.c", i), include+fmt.Sprintf("static int calls = %d;\nint f%d(void) {\n\tcalls++;\n\treturn %s;\n}\nint c%d(void) { return calls; }\n", i, i, one, i))
		text += fmt.Sprintf("int f%d(void);\nint c%d(void);\n", i, i)
		sum += fmt.Sprintf(" + f%d()", i)
	}
	write("main.c", text+"int main(void) {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d sum=%d c7=%d\\n\", tick, "+sum+", c7());\n\t\tfflush(stdout);\n\t\tusleep(20000);\n\t}\n}\n")
	db := []command{{dir, filepath.Join(dir, "main.c"), []string{env("CC", "cc"), "-g", "-O0", "-c", "main.c", "-o", "main.c.o"}}}
	for i := range n {
		name := fmt.Sprintf("f%d.c", i)
		db = append(db, command{dir, filepath.Join(dir, name), []string{env("CC", "cc"), "-g", "-O0", "-c", name, "-o", name + ".o"}})
	}
	var objs []string
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, e := range db {
		objs = append(objs, e.Arguments[len(e.Arguments)-1])
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			a.sh(e.Arguments...)
			<-sem
		}()
	}
	wg.Wait()
	a.sh(append([]string{env("CC", "cc"), "-o", "app"}, objs...)...)
	b, _ := json.Marshal(db)
	write("compile_commands.json", string(b))
	a.stalled()

	best := time.Hour
	for range 3 {
		a = &app{t: t, dir: dir, done: make(chan error, 1)}
		t0 := time.Now()
		a.start("off", nil)
		if best = min(best, time.Since(t0)); best < time.Second {
			break
		}
		a.cmd.Process.Signal(sigterm)
		a.ends(143)
	}
	t.Logf("started in %v", best)
	if best > 2*time.Second {
		t.Errorf("it took %v to start", best)
	}
	a.release()
	a.waitLogNote("compiled every file once")
	a.calls()
	a.patched(a.edit("f7.c", "calls++;", "calls += 1000;"), "f7")
	if c := a.calls(); len(c) != 1 {
		t.Errorf("want one compile: %s", c)
	}
	if st := a.next(); st.num("c7") < 1000 || st.num("c7")%1000 < 7 {
		t.Errorf("calls lost its value: %v", st)
	}
	a.edit("shared.h", "x + 0", "x + 1")
	a.poll("all users", func() bool { return a.next()["sum"] == itoa(n+users) })
	if c := a.calls(); len(c) != users {
		t.Errorf("%d compiles for %d files", len(c), users)
	}
}

func (a *app) waitLogNote(text string) {
	a.t.Helper()
	a.poll(fmt.Sprintf("hotcraft to say %q", text), func() bool {
		return strings.Contains(strings.Join(a.snapshot(&a.fast), "\n"), text)
	})
}

// Nothing is compiled yet when these files are saved, so hotcraft has to make
// up what they were.
func TestFirstEdits(t *testing.T) {
	t.Parallel()
	for i, c := range []struct {
		file  string
		edit  []string
		said  string
		field string
		want  string
	}{
		{"util.c", []string{"n++;", "n += 5;"}, "patched c_next", "", ""},
		{"main.cpp", []string{"{10, 20, 30, 40}", "{10, 21, 30, 40}"}, "patched lookup(int)", "lookup", "21"},
		{"main.cpp", []string{"int total = 1000;", "int total = 5;"}, "kept the current value of total", "", ""},
		{"main.cpp", []string{"static int counter = 0;", "static long counter = 0;"}, "the type of counter changed", "", ""},
		{"main.cpp", []string{"return base + x;", "return base + x * 2;"}, "operator()(int) const", "callback", "612"},
		{"main.cpp", []string{"return [base](int x) { return base + x; };", "long more = 5;\n\treturn [more, base](int x) { return base + x + (int)more; };"}, "lambda", "callback", "606"},
		{"main.cpp", []string{"int extra() { return 0; }", "static std::string text = \"four\";\nint extra() { return (int)text.size(); }"}, "patched extra()", "extra", "4"},
		{"app.h", []string{"int a, b;", "int a, b, c;"}, "the layout of Pair changed", "", ""},
		{"app.h", []string{"virtual int area() const { return 0; }", "virtual int grow() { return 1; }\n\tvirtual int area() const { return 0; }"}, "the virtual functions of a class changed", "area", "9"},
		{"app.h", []string{"x * 1", "x * 3"}, "patched scale(int)", "scaled", "21"},
		{"other.cpp", []string{"static int counter = 500; // main.cpp has one too\n", "static int added = 7;\nstatic int counter = 500;\n", "counter += 1;", "counter += added;"}, "patched other_bump()", "", ""},
	} {
		t.Run(itoa(i), func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.stalled()
			a.start("off", nil)
			if said := a.early(c.file, c.edit...); !strings.Contains(said, c.said) {
				t.Errorf("%q: want %q, got %s", c.edit[1], c.said, said)
			}
			st := a.next()
			if c.field != "" {
				a.want(st, c.field, c.want)
			}
			if n := st.num("tick"); st.num("calls") != n || st.num("total") != 1000+n || st.num("other") < 500+n {
				t.Errorf("%q: state was lost: %v", c.edit[1], st)
			}
		})
	}
}

func TestUndoFirstEdit(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalled()
	a.start("off", nil)
	a.patched(a.early("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2")
	a.waitLogNote("compiled every file once")
	a.calls()
	a.patched(a.edit("main.cpp", `"v2"`, `"v1"`), "label()")
	if c := a.calls(); len(c) != 1 {
		t.Errorf("want one compile: %s", c)
	}
	a.want(a.next(), "label", "v1")
	if said := a.edit("main.cpp", `return "v1"`, `return  "v1"`); !strings.Contains(said, "no function changed") {
		t.Errorf("the same as before: %s", said)
	}
}

func TestEarlyUndone(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalled()
	a.start("off", nil)
	path := filepath.Join(a.dir, "main.cpp")
	replace(t, path, `"v1"`, `"v2"`)
	time.Sleep(200 * time.Millisecond)
	if said := a.early("main.cpp", `"v2"`, `"v1"`); !strings.Contains(said, "no function changed") {
		t.Errorf("it was undone before hotcraft was ready: %s", said)
	}
	a.want(a.next(), "label", "v1")
	a.patched(a.edit("main.cpp", `"v1"`, `"v3"`), "label()")
}

// Only the compiler knows this header, so nobody noticed the save.
func TestEarlyUnknownHeader(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"refused", "restart"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.write("hidden.h", "inline int hidden() { return 0; }\n")
			replace(t, filepath.Join(a.dir, "main.cpp"), "// EXTRA", "#define HEADER \"hidden.h\"\n#include HEADER", "int extra() { return 0; }", "int extra() { return hidden(); }")
			a.sh("sh", "build.sh")
			a.stalled()
			from := 0
			if how == "restart" {
				a.startBuild()
			} else {
				a.start("off", nil)
			}
			from = len(a.snapshot(&a.log))
			replace(t, filepath.Join(a.dir, "hidden.h"), "return 0", "return 5")
			time.Sleep(200 * time.Millisecond)
			a.release()
			a.waitLogFrom(from, "hidden.h changed before hcc had compiled main.cpp")
			if how == "restart" {
				a.waitLogFrom(from, "● restarted")
				a.want(a.next(), "extra", "5")
				return
			}
			a.want(a.next(), "extra", "0")
			if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "not patched") {
				t.Errorf("not refused: %s", said)
			}
			a.patched(a.edit("other.cpp", "return scale(7);", "return scale(8);"), "other_scaled()")
		})
	}
}

// It was changed after the build, but before hcc began.
func TestUnknownHeaderBefore(t *testing.T) {
	t.Parallel()
	for name, touch := range map[string]bool{"newer than the program": false, "newer than the object file": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.write("hidden.h", "inline int hidden() { return 0; }\n")
			replace(t, filepath.Join(a.dir, "main.cpp"), "// EXTRA", "#define HEADER \"hidden.h\"\n#include HEADER", "int extra() { return 0; }", "int extra() { return hidden(); }")
			a.sh("sh", "build.sh")
			time.Sleep(20 * time.Millisecond)
			replace(t, filepath.Join(a.dir, "hidden.h"), "return 0", "return 5")
			why := "hidden.h was changed after app was built"
			if touch {
				time.Sleep(20 * time.Millisecond)
				os.Chtimes(filepath.Join(a.dir, "app"), time.Now(), time.Now())
				why = "hidden.h was changed after main.cpp was compiled, and the build didn't notice"
			}
			if !touch {
				a.doctor(0, "! "+why, "hcc run builds it first, with sh build.sh")
			}
			a.start("off", nil)
			if touch {
				a.waitLogNote("compiled every file once")
			} else {
				a.waitLog(why)
			}
			if said := a.edit("main.cpp", `"v1"`, `"v2"`); !strings.Contains(said, "not patched") || !strings.Contains(said, why) {
				t.Errorf("not refused: %s", said)
			}
			a.want(a.next(), "extra", "0", "label", "v1")
			a.patched(a.edit("other.cpp", "return scale(7);", "return scale(8);"), "other_scaled()")
		})
	}
}

// The build doesn't know either that the program needs it.
func TestUnknownHeaderOfBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.write("hidden.h", "inline int hidden() { return 0; }\n")
	replace(t, filepath.Join(a.dir, "main.cpp"), "// EXTRA", "#define HEADER \"hidden.h\"\n#include HEADER", "int extra() { return 0; }", "int extra() { return hidden(); }")
	a.sh("sh", "build.sh")
	time.Sleep(20 * time.Millisecond)
	replace(t, filepath.Join(a.dir, "hidden.h"), "return 0", "return 5")
	a.start("off", []string{"-build", "true"})
	a.waitLog("the build command ended well but didn't bring " + filepath.Join(a.dir, "app") + " up to date: " + filepath.Join(a.dir, "hidden.h") + " is newer")
	a.want(a.next(), "extra", "0")
}

// The files name each other by absolute paths, as CMake makes them.
func TestEarlyCMake(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"cmake", "make"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	for name, more := range map[string]string{
		"one by one":         "",
		"unity build":        "set_target_properties(app PROPERTIES UNITY_BUILD ON)\n",
		"precompiled header": "target_precompile_headers(app PRIVATE app.h)\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			replace(t, filepath.Join(a.dir, "other.cpp"), "static int counter = 500;", "static int counter2 = 500;", "counter += 1;\n\treturn counter;", "counter2 += 1;\n\treturn counter2;")
			replace(t, filepath.Join(a.dir, "app.h"), "#pragma once\n", "#pragma once\n#ifdef __cplusplus\n", "extern int (*const hots[64])(int);\n", "extern int (*const hots[64])(int);\n#endif\n")
			a.write("CMakeLists.txt", "cmake_minimum_required(VERSION 3.20)\nproject(app C CXX)\nset(CMAKE_CXX_STANDARD 17)\nset(CMAKE_EXPORT_COMPILE_COMMANDS ON)\nfind_package(Threads)\nadd_executable(app hot.cpp main.cpp other.cpp util.c)\ntarget_link_libraries(app Threads::Threads)\n"+more)
			out := filepath.Join(a.dir, "out")
			a.sh("cmake", "-S", ".", "-B", out, "-G", "Unix Makefiles", "-DCMAKE_BUILD_TYPE=Debug", "-DCMAKE_C_COMPILER="+env("CC", "cc"), "-DCMAKE_CXX_COMPILER="+env("CXX", "c++"))
			a.sh("cmake", "--build", out)
			a.write("wrapped.sh", "#!/bin/sh\n"+a.hold()+"\nexec \"$@\"\n")
			os.Chmod(filepath.Join(a.dir, "wrapped.sh"), 0o755)
			replaceAll(t, filepath.Join(out, "compile_commands.json"), `"command": "`, `"command": "`+a.dir+`/wrapped.sh `)
			a.touch("hold")
			a.launch("off", []string{"-p", out}, filepath.Join(out, "app"))
			a.waitLog("watching")
			first := a.next()
			a.patched(a.early("app.h", "x * 1", "x * 3"), "scale(int)")
			a.want(a.next(), "scaled", "21")
			a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
			st := a.next()
			a.want(st, "label", "v2", "pid", first["pid"])
			if n := st.num("tick"); st.num("calls") != n || st.num("total") != 1000+n {
				t.Errorf("state was lost: %v", st)
			}
		})
	}
}

func replaceAll(t *testing.T, path, old, new string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil && !strings.Contains(string(b), old) {
		err = fmt.Errorf("no %s in %s", old, path)
	}
	if err == nil {
		err = os.WriteFile(path, []byte(strings.ReplaceAll(string(b), old, new)), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestEarlyLibraries(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.stalled()
	a.start("off", nil, a.dir)
	first := a.loads(true)
	a.patched(a.early("engine.cpp", "counter * 1", "counter * 1 + 100000"), "engine_tick()")
	st := a.next()
	a.want(st, "engine", itoa(100500+st.num("tick")), "pid", first["pid"])
	a.patched(a.edit("shared.h", "x * 1", "x * 3"), "scale(int)")
	a.want(a.next(), "scaled", "21/21")
	a.patched(a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2"), "plugin_tick")
	a.loads(false)
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012")
}

// The library is loaded after the first save, and older than that.
func TestEarlyPlugin(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.stalled()
	a.start("off", nil, a.dir)
	if said := a.early("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2"); !strings.Contains(said, "not in the running program now: plugin.cpp") {
		t.Errorf("the plugin isn't loaded: %s", said)
	}
	a.want(a.loadsPatched("plugin_tick"), "plugin", "9012")
}

// Each lambda is still the one that the program made, also if the first save
// moves them to other lines.
func TestEarlyLambdas(t *testing.T) {
	t.Parallel()
	const one, two = "\t*to++ = [a](int x) { return x + a + 7001; };\n", "\t*to++ = [a](int x) { return x * a + 7002; };\n"
	const more = "\t*to++ = [a](int x) { return x - a * 2 + 7005; };\n"
	for name, now := range map[string]string{"swapped": two + one, "one more": more + one + two, "both": two + more + one} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "closures")
			a.stalled()
			a.start("off", nil)
			c := newClosures(a)
			time.AfterFunc(500*time.Millisecond, a.release)
			c.save("early", one+two, now)
			c.save("a change of one", "x + a + 7001", "x + a + 7101")
			c.save("the change undone", "7101", "7001")
			c.save("back", now, one+two)
		})
	}
}

const picks = `
inline int (*pick(bool first))(ARG) {
	if (first) return [](ARG) { return FIRST; };
	return [](ARG) { return SECOND; };
}
`

// The new layout gives each lambda the code that the other had.
func TestEarlyLayoutOfLambdas(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "carry", framesOptions(t))
	replace(t, filepath.Join(a.dir, "carry.h"), "struct Slime {", strings.NewReplacer("ARG", "const Hero &h", "FIRST", "h.x", "SECOND", "h.lives").Replace(picks)+"struct Slime {")
	replace(t, filepath.Join(a.dir, "main.cpp"), "static void round(int tick) {\n", "static int (*first)(const Hero &) = game::pick(true), (*second)(const Hero &) = game::pick(false);\nstatic void round(int tick) {\n",
		"extra(world.hero)", "10 * (first(world.hero) == world.hero.x) + (second(world.hero) == world.hero.lives)")
	a.sh("sh", "build.sh")
	a.stalled()
	a.start("off", nil, a.dir)
	first := a.next()
	a.want(first, "extra", "11")
	const was, moved = "int x = 1;", "int x = 1;\n\tint lives = 3;\n\tint armour = 4;"
	said := a.early("carry.h", "\tint lives = 3;\n", "", was, moved)
	if runtime.GOOS == "linux" && strings.Contains(said, "the stacks of the threads can't be read") {
		a.refused(said, "a layout changed")
		a.edit("carry.h", "\t// NEW", "\tint lives = 3;\n\t// NEW", moved, was)
		a.patched(a.edit("main.cpp", "10 * (first", "20 * (first"), "*")
		a.want(a.next(), "extra", "21", "lives", first["lives"], "pid", first["pid"])
		if !a.signals() {
			t.Error("hotcraft could have read the stacks")
		}
		return
	}
	a.patched(said, "round(int)", "*")
	a.want(a.next(), "extra", "11", "lives", first["lives"], "pid", first["pid"])
}

// The program and its library share these lambdas.
func TestEarlyLambdasOfLibrary(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	replace(t, filepath.Join(a.dir, "shared.h"), "int engine_tick();", strings.NewReplacer("ARG", "int x", "FIRST", "x + 701", "SECOND", "x + 702").Replace(picks)+"int engine_tick();")
	const held = "{ static int (*held)(int) = pick(true); return held(0) * 1000 + pick(false)(0); }"
	replace(t, filepath.Join(a.dir, "main.cpp"), "int extra() { return 0; }", "int extra() "+held)
	replace(t, filepath.Join(a.dir, "engine.cpp"), "int engine_scaled() { return scale(7); }", "int engine_scaled() "+held)
	a.sh("sh", "build.sh")
	a.stalled()
	a.start("off", nil, a.dir)
	first := a.next()
	a.want(first, "extra", "701702", "scaled", "7/701702")
	a.patched(a.early("shared.h", "\tif (first)", "\tint more = [](int x) { return x + 703; }(0);\n\tif (first && more)"), "pick(bool)")
	a.want(a.next(), "extra", "701702", "scaled", "7/701702")
	a.patched(a.edit("shared.h", "x + 701", "x + 711"), "*")
	a.want(a.next(), "extra", "711702", "scaled", "7/711702", "pid", first["pid"])
}

func TestEarlyNewFile(t *testing.T) {
	t.Parallel()
	a := build(t, "files")
	a.stalled()
	a.start("off", nil)
	first := a.next()
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.patched(a.early("main.cpp", oldExtra, newExtra), "extra()", "*")
	a.want(a.counts("extra", 2), "pid", first["pid"])
}

func TestEarlyOptimised(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(string) []string { return []string{"-g", "-O2"} })
	a.stalled()
	a.start("off", nil)
	a.waitLog("! the program is built with -O2")
	a.patched(a.early("other.cpp", "side * side", "side * side + 1"), "Square::area() const", "*")
	a.want(a.next(), "area", "10")
	for i, l := range a.snapshot(&a.log) {
		if i > 1 && strings.Contains(l, "is built with -O2") {
			t.Errorf("said again: %s", l)
		}
	}
}

func TestEarlyDeoptimize(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
	a.stalled()
	a.start("off", nil)
	a.want(a.next(), "how", "fast/fast")
	time.AfterFunc(300*time.Millisecond, a.release)
	a.switched("deoptimize", "work.cpp")
	a.want(a.next(), "how", "plain/plain")
}

func TestEarlyCrash(t *testing.T) {
	t.Parallel()
	a := build(t, "crash")
	a.stalled()
	a.start("off", nil)
	before := a.next()
	said := make(chan string)
	go func() { said <- a.crashes("a / b", "a / (b - 2)") }()
	time.Sleep(300 * time.Millisecond)
	a.release()
	a.matches(<-said, `ratio\(int, int\) at`)
	a.matches(a.goesOn("a / (b - 2)", "a / b"), `ratio\(int, int\) runs again`)
	a.kept(before)
}

func TestEarlyRestart(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalled()
	a.startBuild()
	first := a.next()
	time.AfterFunc(500*time.Millisecond, a.release)
	st := a.takenAlong(first, "main.cpp", "int total = 1000;", "int total = atoi(\"5000\");")
	if st.num("total") != 5000+st.num("tick") {
		t.Errorf("want the new initial value: %v", st)
	}
	a.patched(a.edit("other.cpp", "return scale(7);", "return scale(8);"), "other_scaled()")
}

// Some editors build on a save: the new object files aren't the program's.
func TestOwnBuildMeanwhile(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalled()
	a.start("off", nil)
	first := a.next()
	replace(t, filepath.Join(a.dir, "main.cpp"), `"v1"`, `"v2"`)
	time.Sleep(200 * time.Millisecond)
	a.sh("sh", "build.sh")
	a.patched(a.early("util.c", `"c1"`, `"c2"`), "*")
	st := a.next()
	a.want(st, "label", "v2", "pid", first["pid"])
	if !strings.HasSuffix(st["c"], "/c2") {
		t.Errorf("c_name isn't new: %v", st)
	}
}

func TestOldObject(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	time.Sleep(20 * time.Millisecond)
	os.Chtimes(filepath.Join(a.dir, "util.c"), time.Now(), time.Now())
	a.launch("off", []string{"-p", a.dir}, filepath.Join(a.dir, "app"))
	a.poll("hotcraft to end", func() bool { return len(a.snapshot(&a.log)) > 0 })
	if said := a.snapshot(&a.log)[0]; !strings.Contains(said, "util.c was changed after "+filepath.Join(a.dir, "app")+" was built") {
		t.Errorf("hotcraft said %s", said)
	}
	a.ends(1)
}

// A header that a source only seems to use may be as new as it likes.
func TestOtherHeader(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	replace(t, filepath.Join(a.dir, "main.cpp"), "// EXTRA", "#ifdef NEVER\n#include \"never.h\"\n#endif")
	a.write("never.h", "")
	a.sh("sh", "build.sh")
	time.Sleep(20 * time.Millisecond)
	a.write("never.h", "int never;\n")
	a.start("off", nil)
	a.waitLogNote("compiled every file once") // now hcc knows who uses it
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.quiet(func() { a.write("never.h", "long never;\n") })
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
}

// The program is newer than the header, but was linked from older objects.
func TestOnlyLinkedAgain(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"early", "late"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			time.Sleep(20 * time.Millisecond)
			replace(t, filepath.Join(a.dir, "app.h"), "x * 1", "x * 5")
			time.Sleep(20 * time.Millisecond)
			os.Chtimes(filepath.Join(a.dir, "app"), time.Now(), time.Now())
			a.stalled()
			a.start("off", nil)
			save := a.early
			if when == "late" {
				a.release()
				a.waitLogNote("compiled every file once")
				save = a.edit
			}
			if said := save("main.cpp", "counter += 1;", "counter += 2;"); !strings.Contains(said, "not patched") || !strings.Contains(said, "app.h was changed after main.cpp was compiled") {
				t.Errorf("the program lacks a change: %s", said)
			}
			a.patched(a.edit("util.c", `"c1"`, `"c2"`), "c_name")
		})
	}
}

func TestNoObjects(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	objs, _ := filepath.Glob(filepath.Join(a.dir, "*.o"))
	for _, o := range objs {
		os.Remove(o)
	}
	a.stalled()
	a.start("off", nil)
	a.patched(a.early("main.cpp", "counter += 1;", "counter += 1; counter += 100000;"), "step(int)")
	st := a.next()
	if c := st.num("counter"); c < 100000 || c%100000 != st.num("tick") {
		t.Errorf("counter: %v", st)
	}
}

// The build knows options for a file that hotcraft's own compile fails with.
func TestFirstCompileFails(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.write("only.sh", "#!/bin/sh\ncase \"$*\" in *'-c util.c '*) [ -e fixed ] || { echo 'util.c:1:1: error: not today' >&2; exit 1; };; esac\nexec \"$@\"\n")
	os.Chmod(filepath.Join(a.dir, "only.sh"), 0o755)
	a.commands(func(db []command) []command {
		for i := range db {
			db[i].Arguments = append([]string{filepath.Join(a.dir, "only.sh")}, db[i].Arguments...)
		}
		return db
	})
	a.start("off", nil)
	a.waitLog("compile error")
	a.waitLog("not today")
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	if said := a.edit("app.h", "x * 1", "x * 3"); !strings.Contains(said, "not today") {
		t.Errorf("one file isn't known: %s", said)
	}
	a.want(a.next(), "label", "v2", "scaled", "7")
	a.touch("fixed")
	a.edit("other.cpp", "return scale(7);", "return scale(8);")
	a.waitLogFrom(from, "patched other_scaled(), scale(int)")
	a.want(a.next(), "label", "v2", "scaled", "24")
}

func TestHeaderDuringFirstBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.touch("late")
	a.launch("off", []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}, a.dir+"/app")
	a.waitLog("building")
	time.Sleep(time.Second)
	replace(t, a.dir+"/app.h", "x * 1", "x * 3")
	a.waitLog("watching")
	os.Remove(a.dir + "/late")
	a.poll("the header's change", func() bool { return a.next()["scaled"] == "21" })
}

// Leaving doesn't wait for the compilers.
func TestQuitEarly(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalled()
	a.start("off", nil)
	t0 := time.Now()
	a.cmd.Process.Signal(sigterm)
	a.ends(143)
	if d := time.Since(t0); d > 3*time.Second {
		t.Errorf("it took %v", d)
	}
	if left, _ := exec.Command("pgrep", "-f", a.dir+"/wrapped.sh").Output(); len(left) > 0 {
		t.Errorf("compilers go on: %s", left)
	}
}
