package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// tests has 40 files. shapes_test.cpp needs 5: nobody calls plugin.cpp, but it counts itself at startup.
func tests(t *testing.T, generator string) *app {
	t.Helper()
	for _, tool := range []string{"cmake", generator} {
		if _, err := exec.LookPath(tool); err != nil && os.Getenv("CI") == "" {
			t.Skipf("%s is not installed", tool)
		}
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, dir: dir, done: make(chan error, 1), env: []string{"HOME=" + dir, "XDG_CACHE_HOME=" + dir + "/cache"}}
	lib, tests := []string{"lib/area.cpp", "lib/scale.cpp", "lib/extra.cpp"}, []string{"tests/main.cpp", "tests/shapes_test.cpp", "tests/plugin.cpp"}
	files := map[string]string{
		"central.h": "#pragma once\nint area(int w, int h);\nint scale(int n);\nint extra();\n",
		"tests/framework.h": `#pragma once
#include "../central.h"
struct Case {
	Case(const char *name, int (*run)(const char *));
	const char *name;
	int (*run)(const char *);
	Case *next;
};
#define TEST(name) static int name(const char *arg); static Case case_##name(#name, name); static int name(const char *arg)
extern int plugins;
`,
		"tests/main.cpp": `#include "framework.h"
#include <cstdio>
#include <cstring>
static Case *first;
int plugins;
Case::Case(const char *n, int (*r)(const char *)) : name(n), run(r), next(first) { first = this; }
int main(int argc, char **argv) {
	int failed = 0;
	for (Case *c = first; c; c = c->next)
		if (!std::strcmp(argv[1], c->name)) {
			std::printf("test=%s plugins=%d\n", c->name, plugins);
			failed += c->run(argc > 2 ? argv[2] : "");
		}
	return failed;
}
`,
		"tests/shapes_test.cpp": `#include "framework.h"
#include <cstdio>
#include <cstring>
#include <unistd.h>
static int check() { return area(3, 4); }
TEST(shapes) {
	int n = 0;
	do {
		std::printf("area=%d tick=%d pid=%d\n", check(), ++n, (int)getpid());
		std::fflush(stdout);
		usleep(10000);
	} while (!std::strcmp(arg, "loop"));
	return !std::strcmp(arg, "fail") ? 7 : 0;
}
`,
		"tests/plugin.cpp": "#include \"framework.h\"\nstatic int loaded = ++plugins;\n",
		"lib/area.cpp":     "#include \"../central.h\"\nstruct Size { int w, h; };\nstatic Size last;\nint area(int w, int h) {\n\tlast = {w, h};\n\treturn scale(w * h);\n}\n",
		"lib/scale.cpp":    "#include \"../central.h\"\nint scale(int n) { return n * 10; }\n",
		"lib/extra.cpp":    "#include \"../central.h\"\nint extra() { return 5; }\n",
	}
	for i := range 28 {
		f := fmt.Sprintf("lib/slow%d.cpp", i)
		files[f] = fmt.Sprintf("#include \"../central.h\"\nint slow%d() { return area(%d, 1); }\n", i, i)
		lib = append(lib, f)
	}
	for i := range 6 {
		f := fmt.Sprintf("tests/slow%d_test.cpp", i)
		files[f] = fmt.Sprintf("#include \"framework.h\"\nint slow%d();\nTEST(other%d) { return slow%d(); }\n", i, i, i)
		tests = append(tests, f)
	}
	files["cxx"] = `#!/bin/sh
for a; do case $a in *.cpp) src=$a;; esac; done
case "$*" in *-ffunction-sections*) ;; *) echo "${src##*/}" >> '` + dir + `/compiled';; esac
case $src in
*/slow*) [ ! -e '` + dir + `/slow' ] || sleep 30;;
*/area.cpp)
	if [ -e '` + dir + `/hold' ]; then
		"$@" || exit
		touch '` + dir + `/held'
		while [ -e '` + dir + `/hold' ]; do sleep 0.01; done
		for a; do case $a in *.o) touch "$a";; esac; done
		exit
	fi;;
esac
exec "$@"
`
	files["CMakeLists.txt"] = `cmake_minimum_required(VERSION 3.16)
project(shapes CXX)
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)
add_library(engine STATIC ` + strings.Join(lib, " ") + `)
add_executable(checks ` + strings.Join(tests, " ") + `)
target_link_libraries(checks engine m)
set_target_properties(checks PROPERTIES OUTPUT_NAME "all tests")
`
	for f, text := range files {
		p := filepath.Join(dir, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if len(lib)+len(tests) != 40 {
		t.Fatalf("%d files", len(lib)+len(tests))
	}
	a.sh("cmake", "-G", map[string]string{"ninja": "Ninja", "make": "Unix Makefiles"}[generator], "-B", "build", "-DCMAKE_BUILD_TYPE=Debug", "-DCMAKE_CXX_COMPILER_LAUNCHER="+dir+"/cxx")
	return a
}

func (a *app) compiled() string {
	b, _ := os.ReadFile(a.dir + "/compiled")
	os.Remove(a.dir + "/compiled")
	f := strings.Fields(string(b))
	slices.Sort(f)
	return strings.Join(f, " ")
}

// halfway waits until area.cpp is compiled, in a compile that goes on as long as the file "hold" is there.
func (a *app) halfway() {
	a.t.Helper()
	a.poll("a compile of area.cpp", func() bool { _, err := os.Stat(a.dir + "/held"); return err == nil })
}

func (a *app) once(name string, args ...string) (stdout, stderr string, code int) {
	a.t.Helper()
	var out, err strings.Builder
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.Env = a.dir, &out, &err, append(os.Environ(), a.env...)
	if e := cmd.Run(); cmd.ProcessState == nil {
		a.t.Fatal(e)
	}
	return out.String(), err.String(), cmd.ProcessState.ExitCode()
}

func TestPartialNinja(t *testing.T) { testPartial(t, "ninja") }
func TestPartialMake(t *testing.T)  { testPartial(t, "make") }

func testPartial(t *testing.T, generator string) {
	t.Parallel()
	a := tests(t, generator)
	const needed = "area.cpp main.cpp plugin.cpp scale.cpp shapes_test.cpp"

	// Nothing says yet what the other tests do at startup.
	out, said, code := a.once(bin, "test", "tests/shapes_test.cpp", "--", "shapes")
	first := a.compiled()
	if want := needed + " slow0_test.cpp slow1_test.cpp slow2_test.cpp slow3_test.cpp slow4_test.cpp slow5_test.cpp"; code != 0 || first != want || !strings.Contains(out, "area=120") {
		t.Fatalf("status %d, compiled %s: %s\n%s", code, first, out, said)
	}
	if !strings.Contains(said, "shapes_test.cpp needs 5 of the 40 files of all tests, without 6 other tests") || !strings.Contains(said, "never compiled: 29 of the others") {
		t.Error(said)
	}

	a.sh("cmake", "--build", "build", "-j8")
	a.compiled()
	for arg, status := range map[string]int{"": 0, "fail": 7} {
		whole, _, code := a.once(a.dir+"/build/all tests", "shapes", arg)
		part, said, code2 := a.once(bin, "test", "tests/shapes_test.cpp", "--", "shapes", arg)
		whole, _, _ = strings.Cut(whole, " pid=")
		part, _, _ = strings.Cut(part, " pid=")
		if whole != part || code != status || code2 != status || !strings.Contains(part, "plugins=1\narea=120") {
			t.Errorf("status %d and %d, output:\n%s\nand\n%s\n%s", code, code2, whole, part, said)
		}
	}
	if c := a.compiled(); c != "" {
		t.Errorf("compiled again: %s", c)
	}

	replace(t, a.dir+"/central.h", "int extra();", "int extra(); // changed")
	a.begin(os.Getenv("HOTCRAFT_FAST"), "test", "-v", "-p", a.dir+"/build", a.dir+"/tests/shapes_test.cpp", "--", "shapes", "loop")
	a.waitLog("watching")
	was := a.next()
	a.want(was, "area", "120")
	if c := a.compiled(); c != needed {
		t.Errorf("compiled %s", c)
	}

	replace(t, a.dir+"/lib/slow1.cpp", "1, 1", "2, 1")
	a.waitLog("slow1.cpp: not part of this program")
	if out, err := a.hccArgs("ran", "-seconds", "0.2", "-pid", itoa(a.cmd.Process.Pid)); err != nil || !strings.Contains(out, "nothing ran but the 3 functions that run all the time") {
		t.Errorf("hcc ran: %v\n%s", err, out)
	}

	a.patched(a.edit("lib/area.cpp", "scale(w * h)", "scale(w * h) + 1"), "area(int, int)")
	now := a.next()
	a.want(now, "area", "121", "pid", was["pid"])
	if now.num("tick") <= was.num("tick") {
		t.Errorf("state was lost: %v", now)
	}

	// A file of the project that this program was built without goes live, and the next build has it.
	was = now
	said = a.edit("lib/area.cpp", "+ 1", "+ extra()")
	a.patched(said, "area(int, int)")
	contains(t, said, "extra.cpp is new in the program")
	now = a.next()
	a.want(now, "area", "125", "pid", was["pid"])
	if now.num("tick") <= was.num("tick") {
		t.Errorf("state was lost: %v", now)
	}
	if c := a.compiled(); c != "" {
		t.Errorf("a build compiled %s for a patch", c)
	}
	now = a.restarted(now, "lib/area.cpp", "int w, h;", "int w, h, d;")
	a.want(now, "area", "125")
	if c := a.compiled(); c != "area.cpp extra.cpp" {
		t.Errorf("compiled %s for the restart", c)
	}
	replace(t, a.dir+"/lib/extra.cpp", "5", "6")
	a.waitLog("patched extra()")
	a.want(a.next(), "area", "126", "pid", now["pid"])
	now = a.restartAlong(now)
	a.want(now, "area", "126")
	a.want(a.takenAlong(now, "lib/area.cpp", "int w, h, d;", "int w, h, d, e;", "+ extra()", "+ extra() * 2"), "area", "132")
	if c := a.compiled(); c != "" {
		t.Errorf("compiled %s, although the build has extra.cpp", c)
	}
	a.end()
	if said := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(said, "old build") {
		t.Errorf("hcc test builds its program itself: %s", said)
	}
	out, said, code = a.once(bin, "test", "tests/shapes_test.cpp", "--", "shapes")
	if c := a.compiled(); code != 0 || !strings.Contains(out, "area=132") || c != "area.cpp extra.cpp" {
		t.Errorf("the next hcc test: status %d, compiled %s: %s\n%s", code, c, out, said)
	}
}

func TestPartialDuringBuild(t *testing.T) {
	t.Parallel()
	a := tests(t, "ninja")
	a.sh("cmake", "--build", "build", "-j8")
	replace(t, a.dir+"/central.h", "int extra();", "int extra(); // changed")
	a.touch("slow")
	a.touch("hold")
	a.compiled()
	build := exec.Command("ninja", "-C", a.dir+"/build", "-j50")
	if err := build.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- build.Wait() }()
	defer func() {
		build.Process.Signal(sigterm)
		<-ended
	}()
	a.halfway()
	a.begin(os.Getenv("HOTCRAFT_FAST"), "test", a.dir+"/tests/shapes_test.cpp", "--", "shapes")
	a.waitLog("a build is running in " + a.dir + "/build")
	os.Remove(a.dir + "/hold")
	err := <-a.done
	a.done <- err
	if len(ended) > 0 {
		t.Error("the build ended before the test")
	}
	if out := strings.Join(a.snapshot(&a.out), "\n"); err != nil || !strings.Contains(out, "area=120") {
		t.Errorf("%v: %s", err, out)
	}
	if n := strings.Count(a.compiled(), "area.cpp"); n != 1 {
		t.Errorf("area.cpp was compiled %d times", n)
	}
}

// The object file is newer than the save, but doesn't have it.
func TestPartialSave(t *testing.T) {
	t.Parallel()
	a := tests(t, "ninja")
	a.sh("cmake", "--build", "build", "-j8")
	a.touch("hold")
	replace(t, a.dir+"/lib/area.cpp", "scale(w * h)", "scale(w * h) + 1")
	a.begin(os.Getenv("HOTCRAFT_FAST"), "test", "-v", a.dir+"/tests/shapes_test.cpp", "--", "shapes", "loop")
	a.halfway()
	replace(t, a.dir+"/lib/area.cpp", "+ 1", "+ 2")
	os.Remove(a.dir + "/hold")
	a.waitLog("a file was saved during the build")
	a.waitLog("watching")
	a.want(a.next(), "area", "122")
	a.patched(a.edit("lib/area.cpp", "+ 2", "+ 3"), "area(int, int)")
	a.want(a.next(), "area", "123")
}

func TestPartialAssembly(t *testing.T) {
	t.Parallel()
	a := tests(t, "ninja")
	replace(t, a.dir+"/CMakeLists.txt", "shapes CXX", "shapes CXX ASM", "STATIC ", "STATIC lib/low.S ")
	replace(t, a.dir+"/lib/area.cpp", "int area", "extern \"C\" int low;\nint area", "scale(w * h)", "scale(w * h) + low")
	low := `#ifdef __APPLE__
#define low _low
#else
	.section .note.GNU-stack,"",%progbits
#endif
	.data
	.p2align 2
	.globl low
low:	.long 1
`
	if err := os.WriteFile(a.dir+"/lib/low.S", []byte(low), 0o644); err != nil {
		t.Fatal(err)
	}
	a.sh("cmake", "--build", "build", "-j8")
	a.touch("hold")
	replace(t, a.dir+"/lib/area.cpp", "+ low", "+ low + 1000")
	a.begin(os.Getenv("HOTCRAFT_FAST"), "test", "-v", a.dir+"/tests/shapes_test.cpp", "--", "shapes", "loop")
	a.halfway()
	replace(t, a.dir+"/lib/low.S", ".long 1", ".long 2")
	os.Remove(a.dir + "/hold")
	a.waitLog("watching")
	was := a.next()
	a.want(was, "area", "1122")
	a.edit("lib/low.S", ".long 2", ".long 3")
	a.waitLog("low.S is assembly, which hotcraft can't patch")
	a.waitLog("● restarted")
	a.poll("the new build", func() bool { return a.next()["area"] == "1123" })
}

func TestPartialMistakes(t *testing.T) {
	t.Parallel()
	a := tests(t, "ninja")
	fails := func(want string, args ...string) {
		t.Helper()
		if _, said, code := a.once(bin, append([]string{"test"}, args...)...); code != 1 || !strings.Contains(said, want) {
			t.Errorf("status %d, want %q: %s", code, want, said)
		}
	}
	replace(t, a.dir+"/tests/shapes_test.cpp", "return area(3, 4);", "return area(3, 4)")
	fails("error: expected", "tests/shapes_test.cpp")
	replace(t, a.dir+"/tests/shapes_test.cpp", "return area(3, 4)", "return nowhere();")
	replace(t, a.dir+"/central.h", "int extra();", "int extra(); int nowhere();")
	fails("undefined", "tests/shapes_test.cpp")
	fails("no program is linked from "+a.dir+"/lib/area.cpp directly", "lib/area.cpp")
	fails("central.h isn't in", "central.h")
	replace(t, a.dir+"/tests/shapes_test.cpp", "return nowhere();", "return 1;")
	replace(t, a.dir+"/CMakeLists.txt", "target_link", "add_executable(few tests/main.cpp tests/shapes_test.cpp)\ntarget_link_libraries(few engine)\ntarget_link")
	fails("shapes_test.cpp is part of several programs: all tests, few; choose one with -target", "tests/shapes_test.cpp")
	if out, said, code := a.once(bin, "test", "-target", "few", "tests/shapes_test.cpp", "--", "shapes"); code != 0 || !strings.Contains(out, "plugins=0\narea=1 ") {
		t.Errorf("status %d: %s\n%s", code, out, said)
	}
}

// TestPartialEvents has compilers that name files from the folder of the
// project's own build.
func TestPartialEvents(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ninja"); err != nil && os.Getenv("CI") == "" {
		t.Skip("ninja is not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, dir: dir, done: make(chan error, 1), env: []string{"HOME=" + dir, "XDG_CACHE_HOME=" + dir + "/cache", "TMPDIR=" + temporary(t)}}
	cxx := env("CXX", "c++")
	command := func(name string) string { return cxx + " -g -O0 -c ../" + name + ".cpp -o " + name + ".o" }
	db, _ := json.Marshal([]map[string]string{
		{"directory": dir + "/build", "file": "../one_test.cpp", "command": command("one_test")},
		{"directory": dir + "/build", "file": "../area.cpp", "command": command("area")},
	})
	for name, text := range map[string]string{
		"area.h":   "struct Pair { int a, b; };\nextern Pair pair;\nint area(int n);\n",
		"area.cpp": "#include \"area.h\"\nPair pair = {1, 2};\nint area(int n) { return n * pair.b; }\n",
		"one_test.cpp": `#include "area.h"
#include <stdio.h>
#include <unistd.h>
int main() {
	for (int n = 1;; n++) {
		printf("tick=%d area=%d\n", n, area(3));
		fflush(stdout);
		usleep(10000);
	}
}
`,
		"build/build.ninja": `rule compile
  command = ` + cxx + ` -g -O0 -MD -MF $out.d -c $in -o $out
  deps = gcc
  depfile = $out.d
rule link
  command = ` + cxx + ` $in -o $out
rule again
  command = touch $out
  generator = 1
build build.ninja: again compile_commands.json
build one_test.o: compile ../one_test.cpp
build area.o: compile ../area.cpp
build one_test: link one_test.o area.o
`,
		"build/compile_commands.json": string(db),
	} {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	editor := a.follow(dir)
	a.begin("", "test", "-v", "-manual", dir+"/one_test.cpp")
	if st := editor.next("attached").Status; filepath.Base(st.Program) != "one_test" || !strings.Contains(st.Build, " test -n ") || st.Attached {
		t.Errorf("attached to %+v", st)
	}
	a.waitLog("watching")
	a.want(a.next(), "area", "6")
	a.waitLog("paused")
	a.change("area.h", "int a, b;", "int a, b, c;")
	a.waits("area.h")
	a.says("resume")
	if e := editor.next("restarting"); !slices.Contains(e.Reasons, "the layout of Pair changed") {
		t.Errorf("event %+v", e)
	}
	editor.next("watching")
	a.edit("area.cpp", "return n", "return *(volatile int *)8 + n")
	if e := editor.next("crashed"); e.Signal != "segmentation fault" {
		t.Errorf("event %+v", e)
	}
	a.edit("area.cpp", "return *(volatile int *)8 + n", "return nothing + n")
	if e := editor.next("compile_error"); len(e.Errors) != 1 || e.Errors[0].File != dir+"/area.cpp" || e.Errors[0].Line != 3 {
		t.Errorf("event %+v", e)
	}
	a.edit("area.cpp", "nothing", "1")
	if e := editor.next("patched"); len(e.Errors) > 0 {
		t.Errorf("event %+v", e)
	}
	editor.next("continued")
	a.want(a.next(), "area", "7")
}
