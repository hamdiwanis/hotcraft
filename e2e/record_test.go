package e2e

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func project(t *testing.T, program string) *app {
	t.Helper()
	tmp := tempDir(t)
	a := &app{t: t, dir: filepath.Join(tmp, "a project")}
	if err := os.CopyFS(a.dir, os.DirFS(filepath.Join("testdata", program))); err != nil {
		t.Fatal(err)
	}
	a.cwd = a.dir
	a.env = []string{"XDG_CACHE_HOME=" + filepath.Join(tmp, "cache"), "MAKEFLAGS=-j4"}
	return a
}

func (a *app) building(command string) {
	a.t.Helper()
	a.done, a.out, a.log, a.notes, a.idle, a.fast = make(chan error, 1), nil, nil, nil, nil, nil
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-build", command}, "./app")
	a.mode = "" // a file without a command never gets faster, so don't wait for that
}

func (a *app) running(command string) state {
	a.t.Helper()
	a.building(command)
	a.poll("the build", func() bool {
		_, err := os.Stat(filepath.Join(a.dir, "app"))
		return err == nil
	})
	a.waitLog("watching")
	return a.next()
}

func (a *app) end() {
	a.t.Helper()
	a.cmd.Process.Signal(syscall.SIGTERM)
	a.ends(143)
}

func (a *app) silent() {
	a.t.Helper()
	for _, l := range a.snapshot(&a.log) {
		if strings.Contains(l, "hcc doesn't know") {
			a.t.Errorf("a warning without a reason: %s", l)
		}
	}
}

func (a *app) write(name, text string) {
	a.t.Helper()
	path := filepath.Join(a.dir, name)
	if _, err := os.Stat(path); a.cmd != nil && err != nil {
		if a.wrote == nil {
			a.wrote = map[string]bool{}
		}
		a.wrote[name] = true
	}
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		a.t.Fatal(err)
	}
}

func TestMakefile(t *testing.T) {
	t.Parallel()
	for _, with := range []string{"library", "links"} { // on macOS always links
		t.Run(with, func(t *testing.T) {
			t.Parallel()
			a := project(t, "make")
			a.env = append(a.env, "HOTCRAFT_RECORD_WITH="+with)
			first := a.running("make")
			a.want(first, "width", "3", "title", "part")
			a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
			a.patched(a.edit("lib/part.c", "* 1", "* 2"), "part_width")
			a.patched(a.edit("lib/util.c", "+ 1000", "+ 2000"), "part_count")
			a.patched(a.edit("util.c", "return ++n;", "return ++n + 5000;"), "count")
			now := a.next()
			a.want(now, "label", "v2", "width", "6", "pid", first["pid"], "util", itoa(5000+now.num("tick")), "part", itoa(2000+now.num("tick")))
			a.silent()
			a.end()

			// The build has nothing to do now, except for the last edits.
			a.running("make")
			a.end()
			second := a.running("make -j2")
			a.patched(a.edit("shape.cpp", "side * side", "side + 50"), "Shape::area() const")
			a.patched(a.edit("lib/util.c", "+ 2000", "+ 3000"), "part_count")
			a.want(a.next(), "area", "54", "pid", second["pid"])

			// A new file, without a command and with one.
			a.write("extra.cpp", "#include <cstdlib>\nstatic int seven = std::getenv(\"NONE\") ? 0 : 7;\nint more() { return seven; }\n")
			said := a.edit("main.cpp", "static int extra() { return 0; }", "int more();\nstatic int extra() { return more(); }")
			a.patched(said, "extra()", "*")
			contains(t, said, "extra.cpp is new in the program, compiled like ", "Make sure that the next build has it too")
			a.want(a.next(), "extra", "7", "pid", second["pid"])
			third := a.restarted(second, "shape.h", "int side;", "int side, more;")
			a.want(third, "extra", "7", "label", "v2")
			a.patched(a.edit("extra.cpp", "int more() { return seven;", "static int eight = std::getenv(\"NONE\") ? 0 : 8;\nint more() { return eight;"), "more()")
			a.want(a.next(), "extra", "8", "pid", third["pid"])

			fourth := a.takenAlong(third, "shape.h", "int side, more;", "int side, more, last;")
			a.want(fourth, "extra", "8", "label", "v2", "util", itoa(5000+fourth.num("tick")))
			a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
			a.silent()
		})
	}
}

// TestVariablesOfBuild has a Makefile say in CPATH where a header is.
func TestVariablesOfBuild(t *testing.T) {
	t.Parallel()
	for _, with := range []string{"library", "links"} {
		t.Run(with, func(t *testing.T) {
			t.Parallel()
			a := scratch(t, map[string]string{
				"small/conf.h": "struct S { char pad[4]; int v; };\n", "big/conf.h": "struct S { char pad[64]; int v; };\n",
				"part.h":   "#include <conf.h>\nextern struct S s; int size(void); int other(void);\n",
				"part.c":   "#include \"part.h\"\nstruct S s = {{0}, 7};\nint size(void) { return s.v; }\n",
				"other.c":  "#include \"part.h\"\nint other(void) { return s.v; }\n",
				"main.c":   "#include \"part.h\"\n#include <stdio.h>\n#include <unistd.h>\nint main(void) {\n\tfor (int n = 1;; n++) {\n\t\tprintf(\"n=%d size=%d other=%d\\n\", n, size(), other());\n\t\tfflush(stdout);\n\t\tusleep(20000);\n\t}\n}\n",
				"Makefile": "export CPATH = big\nCFLAGS = -g -O0 -idirafter small\napp: part.o other.o main.o\n\t$(CC) -o $@ $^\n",
			})
			a.cwd, a.env = a.dir, []string{"HOTCRAFT_RECORD_WITH=" + with, "XDG_CACHE_HOME=" + filepath.Join(t.TempDir(), "cache")}
			a.want(a.running("make"), "size", "7", "other", "7")
			a.patched(a.edit("part.c", "return s.v", "return 1000 + s.v"), "size")
			a.want(a.next(), "size", "1007", "other", "7")
		})
	}
}

// TestSecretsOfBuild has a Makefile set variables that nobody else may read.
func TestSecretsOfBuild(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.done = make(chan error, 1)
	a.write("Makefile", "export NIX_CONFIG = access-tokens = hunter2\nexport NIX_LDFLAGS = -L/hunter2\n"+a.text("Makefile"))
	a.launch("off", []string{"-log", "messages", "-build", "make"}, "./app")
	a.poll("hotcraft to watch", func() bool { return strings.Contains(a.text("messages"), "● watching") })
	a.write("main.cpp", strings.Replace(a.text("main.cpp"), `"v1"`, `"v2"`, 1))
	a.poll("the patch", func() bool { return strings.Contains(a.text("messages"), "✓ patched label()") })
	a.end()
	if said, code := a.in("report", "-build", "make", "--", "./app"); code != 0 {
		t.Error(said)
	}
	for _, file := range []string{"messages", "hcc-report.txt"} {
		if text := a.text(file); strings.Contains(text, "hunter2") || strings.Contains(text, "NIX_CONFIG") || !strings.Contains(text, "NIX_LDFLAGS=…") {
			t.Errorf("%s: %s", file, text)
		}
	}
}

func TestOneCommand(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.env = append(a.env, "HOTCRAFT_RESTART=build")
	command := `"${CC:-cc}" -g -O0 -DWIDTH=3 '-DTITLE="a title"' -c util.c lib/part.c && "${CXX:-c++}" -g -O0 -DWIDTH=3 -std=c++17 -Wall -Werror main.cpp shape.cpp -x c++ part.inc -x none util.o part.o -o app -lm`
	a.write("part.inc", "extern \"C\" int part_count() { return 5; }\nextern \"C\" const char *part_title() { return \"inc\"; }\n")
	first := a.running(command)
	a.patched(a.edit("shape.cpp", "side * side", "side + 50"), "Shape::area() const")
	a.patched(a.edit("part.inc", "return 5;", "return 6;"), "part_count")
	a.patched(a.edit("lib/part.c", "* 1", "* 2"), "part_width")
	a.want(a.next(), "area", "54", "part", "6", "width", "6", "pid", first["pid"])
	a.silent()
	second := a.restarted(first, "shape.h", "int side;", "int side, more;")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "pid", second["pid"])
	a.silent()
}

// The program is newer than a save that came too late for it.
func TestSaveDuringOneCommand(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.env = append(a.env, "HOTCRAFT_RESTART=build")
	a.write("build.sh", `set -e
[ app -nt main.cpp ] && [ app -nt shape.h ] || $CXX -g -O0 -std=c++17 main.cpp shape.cpp -x c++ rest.inc -o app
[ ! -e late ] || { rm late; touch compiled; sleep 2; touch app; }
`)
	a.write("rest.inc", "extern \"C\" {\nint util_count() { return 1; }\nint part_count() { return 1; }\nint part_width() { return 1; }\nconst char *part_title() { return \"\"; }\n}\n")
	a.env = append(a.env, "CXX="+env("CXX", "c++"))
	first := a.running("sh build.sh")
	a.touch("late")
	from := len(a.snapshot(&a.log))
	a.edit("shape.h", "int side;", "int side, more;")
	a.poll("the compile", func() bool {
		_, err := os.Stat(filepath.Join(a.dir, "compiled"))
		return err == nil
	})
	a.edit("main.cpp", `"v1"`, `"v2"`)
	a.waitLogFrom(from, "● restarted")
	now := a.next()
	a.want(now, "label", "v2")
	if now["pid"] == first["pid"] {
		t.Errorf("still the old process: %v", now)
	}
}

// make had already seen that shape.cpp hadn't changed.
func TestSaveDuringFirstMake(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.sh("make")
	a.outdate("main.cpp")
	a.write("build.sh", `set -e
[ -e late ] || exec make
make main.o
touch compiled
while [ -e late ]; do sleep 0.05; done
make -o shape.o
`)
	a.touch("late")
	a.building("sh build.sh")
	a.poll("the compile", func() bool {
		_, err := os.Stat(filepath.Join(a.dir, "compiled"))
		return err == nil
	})
	replace(t, filepath.Join(a.dir, "shape.cpp"), "side * side", "side + 50")
	os.Remove(filepath.Join(a.dir, "late"))
	a.waitLog("a file was saved during the build")
	a.waitLog("watching")
	a.want(a.next(), "area", "54")
	a.patched(a.edit("shape.cpp", "side + 50", "side + 60"), "Shape::area() const")
}

func (a *app) outdate(files ...string) {
	a.t.Helper()
	later := time.Now().Add(time.Second)
	for _, f := range files {
		if err := os.Chtimes(filepath.Join(a.dir, f), time.Time{}, later); err != nil {
			a.t.Fatal(err)
		}
	}
	time.Sleep(time.Until(later))
}

func TestBuildLeavesOut(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.sh("make")
	a.outdate("main.cpp")
	first := a.running("make -o shape.o")
	if said := a.edit("shape.cpp", "side * side", "side + 50"); !strings.Contains(said, "a restart is needed") {
		t.Errorf("no restart: %s", said)
	}
	a.waitLog("the build command ended well but didn't bring")
	a.want(a.next(), "area", first["area"], "pid", first["pid"])
}

// The build links the program every time, but doesn't know who uses the header.
func TestNoHeaderRules(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.env = append(a.env, "HOTCRAFT_RESTART=build")
	first := a.running("make DEPS=")
	second := a.restarted(first, "shape.h", "int side;", "int side, more;", "x * 2", "x * 3")
	a.want(second, "area", "16", "twice", "3")
	a.patched(a.edit("shape.h", "x * 3", "x * 4"), "twice(int)")
	a.want(a.next(), "twice", "4", "pid", second["pid"])
}

func TestBuiltBefore(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.sh("make")
	a.building("make")
	select {
	case <-a.done:
	case <-time.After(wait()):
		t.Fatal("hotcraft goes on without a command")
	}
	a.done <- nil
	said := strings.Join(a.snapshot(&a.log), "\n")
	for _, want := range []string{"hcc doesn't know how app is compiled", "run `make clean` once"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in %s", want, said)
		}
	}

	a.outdate("main.cpp", "lib/util.c")
	first := a.running("make")
	a.waitLog("how to compile 3 of 5 files")
	a.waitLog("lib/part.c, shape.cpp, util.c")
	if out, err := a.hccArgs("ran", "-seconds", "0.2", "-pid", itoa(a.cmd.Process.Pid)); err != nil || !strings.Contains(out, "what ran in them isn't listed: lib/part.c, shape.cpp, util.c") {
		t.Errorf("hcc ran: %v\n%s", err, out)
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")

	second := a.restarted(first, "shape.cpp", "side * side", "side + 50")
	a.waitLog("hcc doesn't know how shape.cpp is compiled")
	a.want(second, "label", "v2", "area", "54")
	a.waitLog("how to compile 2 of 5 files")
	a.patched(a.edit("shape.cpp", "side + 50", "side + 60"), "Shape::area() const")

	// part.c and util.c use this header, main.cpp and lib/util.c too.
	third := a.restarted(second, "lib/part.h", "int part_width(void);", "int part_width(void);\nstatic inline int unused(void) { return 1; }")
	a.want(third, "area", "64")
	from := len(a.snapshot(&a.log))
	a.patched(a.edit("lib/part.c", "* 1", "* 2"), "part_width")
	a.want(a.next(), "width", "6", "pid", third["pid"])
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "hcc doesn't know") {
		t.Errorf("still a warning: %s", said)
	}
}

func TestBuiltOutside(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.running("make")
	a.end()
	a.sh("make", "clean")
	a.sh("make")
	a.running("make")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.silent()
	a.end()

	a.sh("make", "clean")
	a.sh("make", "CFLAGS=-g -O0 -Dwidth=wide")
	first := a.running("make")
	a.waitLog("how to compile 1 of 5 files")
	a.waitLog("lib/part.c")
	a.restarted(first, "lib/part.c", "* 1", "* 2")
}

func TestDatabaseWins(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.write("compile_commands.json", "[]")
	a.building("make")
	select {
	case <-a.done:
	case <-time.After(wait()):
		t.Fatal("compile_commands.json wasn't used")
	}
	a.done <- nil
	if said := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(said, "compile_commands.json lists no C or C++ files") {
		t.Error(said)
	}
	filepath.WalkDir(filepath.Join(a.dir, "..", "cache"), func(path string, d fs.DirEntry, err error) error {
		if err == nil && strings.Contains(path, "builds") {
			t.Errorf("something was recorded: %s", path)
		}
		return nil
	})
}

// A folder without a compile_commands.json is no reason not to learn from the build.
func TestNoDatabase(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	a.done = make(chan error, 1)
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", ".", "-build", "make"}, "./app")
	a.waitLog("there is no compile_commands.json, so hcc learns the commands from the build")
	a.waitLog("watching")
	a.mode = ""
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2")
}
