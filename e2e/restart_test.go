package e2e

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// restarted makes a save that can't be patched and waits for the new build.
func (a *app) restarted(was state, file string, pairs ...string) state {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	if said := a.edit(file, pairs...); !strings.Contains(said, "a restart is needed") {
		a.t.Fatalf("no restart: %s", said)
	}
	a.waitLogFrom(from, "● restarted")
	now := a.next()
	if now["pid"] == was["pid"] {
		a.t.Errorf("still the old process: %v", now)
	}
	if pid := was.num("pid"); alive(pid) {
		a.t.Errorf("the old process %d still runs", pid)
	}
	return now
}

// startRebuild starts a program that is built again for every restart, also
// if the changes could be taken along.
func startRebuild(t *testing.T, program string) *app {
	t.Helper()
	a := build(t, program)
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startBuild()
	return a
}

func (a *app) touch(name string) {
	a.t.Helper()
	if err := os.WriteFile(filepath.Join(a.dir, name), nil, 0o644); err != nil {
		a.t.Fatal(err)
	}
}

// ends waits for hotcraft to end with an exit status.
func (a *app) ends(code int) {
	a.t.Helper()
	a.endsWithin(wait(), code)
}

func (a *app) endsWithin(limit time.Duration, code int) {
	a.t.Helper()
	select {
	case err := <-a.done:
		a.done <- err
		got := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			got = ee.ExitCode()
		}
		if got != code {
			a.t.Errorf("hotcraft ended with %d, want %d", got, code)
		}
	case <-time.After(limit):
		a.t.Error("hotcraft goes on")
	}
}

func TestAutoRestart(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "app")
	first := a.next()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")

	// Patched before, and part of the new build.
	second := a.restarted(first, "app.h", "int a, b;", "int a, b, c;")
	a.want(second, "label", "v2")
	if second.num("counter") != second.num("tick") {
		t.Errorf("not a fresh start: %v", second)
	}

	// The new build is patched like the first one, statics included.
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`, "total += x;", "total += x * 3;"), "step(int)", "label()")
	third := a.next()
	a.want(third, "label", "v3", "pid", second["pid"])
	if third.num("calls") != third.num("tick") || third.num("counter") != third.num("tick") {
		t.Errorf("state was lost: %v", third)
	}

	// And replaced like it.
	fourth := a.restarted(third, "main.cpp", "int total = 1000;", "int total = atoi(\"5000\");")
	a.want(fourth, "label", "v3")
	if fourth.num("total") != 5000+3*fourth.num("tick") {
		t.Errorf("want the new initial value: %v", fourth)
	}
	a.patched(a.edit("other.cpp", "return scale(7);", "return scale(8);"), "other_scaled()")
	a.want(a.next(), "pid", fourth["pid"])
	for _, l := range a.snapshot(&a.log) {
		if strings.Contains(l, "read the new build") && !strings.Contains(l, "(0 files compiled again)") {
			t.Errorf("compiled again what was compiled for the save: %s", l)
		}
	}
}

func TestFailedBuild(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "app")
	before := a.next()

	// A mistake needs no build.
	said := a.edit("main.cpp", `return "v1";`, `return "v1"`)
	if !strings.Contains(said, "compile error") || strings.Contains(said, "building") {
		t.Errorf("want only a compile error: %s", said)
	}
	a.edit("main.cpp", `return "v1"`, `return "v1";`)

	// The program goes on when a build fails, and nothing is forgotten.
	a.touch("broken")
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLogFrom(from, "the build failed (exit status 3); the program goes on with its old code")
	a.waitLogFrom(from, "this build is broken")
	a.want(a.next(), "pid", before["pid"], "label", "v1")
	os.Remove(filepath.Join(a.dir, "broken"))
	after := a.restarted(before, "main.cpp", `"v1"`, `"v2"`)
	a.want(after, "label", "v2")

	// Taking the change back is enough too.
	a.touch("broken")
	from = len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b, c;", "int a, b, c, d;")
	a.waitLogFrom(from, "the build failed")
	if said := a.edit("app.h", "int a, b, c, d;", "int a, b, c;"); !strings.Contains(said, "no function changed") {
		t.Errorf("want nothing to do: %s", said)
	}
	a.want(a.next(), "pid", after["pid"])

	// A build that fails without a word.
	os.WriteFile(filepath.Join(a.dir, "build.sh"), []byte("exit 4\n"), 0o644)
	from = len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b, c;", "int a, b, c, e;")
	a.waitLogFrom(from, "the build failed (exit status 4); the program goes on with its old code")
	a.waitLogFrom(from, "it printed nothing: sh '"+filepath.Join(a.dir, "build.sh")+"'")
	a.edit("app.h", "int a, b, c, e;", "int a, b, c;")
	a.want(a.next(), "pid", after["pid"])

	// A build that does nothing.
	os.WriteFile(filepath.Join(a.dir, "build.sh"), nil, 0o644)
	from = len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b, c;", "int a, b, c, d;")
	a.waitLogFrom(from, "didn't bring "+filepath.Join(a.dir, "app")+" up to date: "+filepath.Join(a.dir, "app.h")+" is newer")
	a.want(a.next(), "pid", after["pid"])
}

func TestCrash(t *testing.T) {
	t.Parallel()
	crashes(t, startBuild(t, "app"))
}

func TestCrashRebuild(t *testing.T) {
	t.Parallel()
	crashes(t, startRebuild(t, "app"))
}

func crashes(t *testing.T, a *app) {
	t.Helper()
	before := a.next()
	const crash = `free((void *)8); return "v1";` // in the heap, so it can't go on
	a.edit("main.cpp", `return "v1";`, crash)
	a.waitLog("the program crashed (")
	from := len(a.snapshot(&a.log))
	a.edit("main.cpp", crash, `return "v2";`)
	a.waitLogFrom(from, "● restarted")
	after := a.next()
	a.want(after, "label", "v2")
	if after["pid"] == before["pid"] {
		t.Errorf("still the old process: %v", after)
	}
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "label", "v3", "pid", after["pid"])

	// A new build that crashes at once.
	from = len(a.snapshot(&a.log))
	a.edit("main.cpp", "int total = 1000;", "int total = *(volatile int *)8;")
	a.waitLogFrom(from, "the program crashed (")
	from = len(a.snapshot(&a.log))
	a.edit("main.cpp", "int total = *(volatile int *)8;", "int total = 1000;")
	a.waitLogFrom(from, "● restarted")
	a.want(a.next(), "label", "v3")

	// Ctrl-C ends the wait.
	from = len(a.snapshot(&a.log))
	a.edit("main.cpp", `return "v3";`, crash)
	a.waitLogFrom(from, "the program crashed (")
	a.cmd.Process.Signal(syscall.SIGINT)
	a.ends(130)
}

func TestSaveDuringBuild(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "app")
	before := a.next()
	a.touch("slow")
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLogFrom(from, "building")
	tick := a.next().num("tick") // it goes on during the build
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	os.Remove(filepath.Join(a.dir, "slow"))
	a.waitLogFrom(from, "● restarted")
	after := a.next()
	a.want(after, "label", "v2")
	if after["pid"] == before["pid"] || tick <= before.num("tick") {
		t.Errorf("before %v, tick %d during the build, then %v", before, tick, after)
	}
	said := strings.Join(a.snapshot(&a.log)[from:], "\n")
	for _, once := range []string{"● restarted", "a restart is needed", "a file was saved during the build"} {
		if n := strings.Count(said, once); n != 1 {
			t.Errorf("%q %d times: %s", once, n, said)
		}
	}
}

// An editor saves a call first and the function a moment later, when the build
// for the restart is under way: before it compiles, or after.
func TestSaveAllDuringBuild(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"slow", "late"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.startBuild()
			before := a.next()
			a.touch(when)
			object := filepath.Join(a.dir, "other.cpp.o")
			was, _ := os.Stat(object)
			from := len(a.snapshot(&a.log))
			a.edit("other.cpp", "int other_scaled() { return scale(7);", "int more();\nint other_scaled() { return scale(7) + more();")
			a.waitLogFrom(from, "building")
			if when == "late" {
				a.poll("the compile", func() bool {
					now, err := os.Stat(object)
					return err == nil && now.ModTime().After(was.ModTime())
				})
			}
			replace(t, a.dir+"/main.cpp", "int main(", "int more() { return 100; }\nint main(")
			os.Remove(filepath.Join(a.dir, when))
			a.waitLogFrom(from, "✓ patched")
			after := a.next()
			a.want(after, "pid", before["pid"], "scaled", strconv.Itoa(before.num("scaled")+100))
			said := strings.Join(a.snapshot(&a.log)[from:], "\n")
			if strings.Count(said, "a restart is needed") != 1 || strings.Count(said, "building") != 1 {
				t.Error(said)
			}
			a.edit("app.h", "int a, b;", "int a, b, c;")
			a.waitLogFrom(from, "● restarted")
			a.want(a.next(), "scaled", after["scaled"])
		})
	}
}

// Taking back what the build was for leaves only what was saved during it.
func TestSaveDuringFailedBuild(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "app")
	before := a.next()
	a.touch("slow")
	a.write("build.sh", strings.Replace(a.text("build.sh"), "[ ! -e broken ]", "sleep 0.2; [ ! -e broken ]", 1))
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLogFrom(from, "building")
	a.touch("broken")
	replace(t, a.dir+"/util.c", `"c1"`, `"c2"`)
	a.waitLogFrom(from, "the build failed")
	os.Remove(filepath.Join(a.dir, "slow"))
	os.Remove(filepath.Join(a.dir, "broken"))
	a.patched(a.edit("app.h", "int a, b, c;", "int a, b;"), "c_name")
	after := a.next()
	a.want(after, "pid", before["pid"])
	if !strings.HasSuffix(after["c"], "/c2") {
		t.Errorf("the change of util.c is lost: %v", after)
	}
}

// A file is saved while the build compiles it. The object file is newer than
// the save then, but has the old code, and make would leave it at that.
func TestSaveDuringCompile(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "app")
	a.touch("late")
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLogFrom(from, "building")
	object := filepath.Join(a.dir, "main.cpp.o")
	was, _ := os.Stat(object)
	a.poll("the compile", func() bool {
		now, err := os.Stat(object)
		return err == nil && now.ModTime().After(was.ModTime())
	})
	time.Sleep(500 * time.Millisecond) // the other files
	a.change("main.cpp", `"v1"`, `"v2"`)
	os.Remove(filepath.Join(a.dir, "late"))
	a.waitLogFrom(from, "● restarted")
	a.want(a.next(), "label", "v2")
}

// The same file is saved during two builds in a row, each time after its
// compile.
func TestSaveDuringBuilds(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.write("build.sh", strings.Replace(a.text("build.sh"), "touch *.o", ":", 1))
	a.startBuild()
	a.touch("late")
	object := filepath.Join(a.dir, "main.cpp.o")
	was, _ := os.Stat(object)
	compiled := func() {
		a.poll("the compile", func() bool {
			now, err := os.Stat(object)
			return err == nil && now.ModTime().After(was.ModTime())
		})
		time.Sleep(500 * time.Millisecond) // the rest of it
	}
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	compiled()
	replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
	a.waitLogFrom(from, "a file was saved during the build") // and the object file is gone
	compiled()
	replace(t, a.dir+"/main.cpp", `"v2"`, `"v3"`)
	os.Remove(filepath.Join(a.dir, "late"))
	a.waitLogFrom(from, "● restarted")
	a.want(a.next(), "label", "v3")
	if a.logged("during every build") > 0 {
		t.Error("the build doesn't write main.cpp")
	}
}

// The same file is saved in each of the builds, just before its object file is
// written. The last build either fails, or its program lacks the save.
func TestSaveInEachBuild(t *testing.T) {
	t.Parallel()
	for _, fails := range []bool{true, false} {
		t.Run(fmt.Sprintf("fails=%v", fails), func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.env = []string{"HOTCRAFT_RESTART=build"}
			script := a.text("build.sh")
			said := []string{"a file was saved during the build", "main.cpp changes during every build"}
			if fails {
				script = strings.Replace(script, "touch *.o;", "touch *.o; exit 3;", 1)
				said = []string{said[0], said[0], said[0]}
			}
			a.write("build.sh", script)
			a.startBuild()
			a.touch("late")
			object := filepath.Join(a.dir, "main.cpp.o")
			was, _ := os.Stat(object)
			a.edit("app.h", "int a, b;", "int a, b, c;")
			for i, text := range said {
				a.poll("the compile", func() bool {
					now, err := os.Stat(object)
					return err == nil && now.ModTime().After(was.ModTime())
				})
				time.Sleep(500 * time.Millisecond) // the rest of it
				saved := len(a.snapshot(&a.log))
				replace(t, a.dir+"/main.cpp", fmt.Sprintf("v%d", i+1), fmt.Sprintf("v%d", i+2))
				a.waitLogFrom(saved, text)
			}
			os.Remove(filepath.Join(a.dir, "late"))
			a.poll("the last save", func() bool { return a.next()["label"] == fmt.Sprintf("v%d", len(said)+1) })
		})
	}
}

func TestSaveDuringFirstBuild(t *testing.T) {
	t.Parallel()
	for _, touch := range []string{"touch *.o", ":"} { // or the object file is older than the save
		t.Run(touch, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.write("build.sh", strings.Replace(a.text("build.sh"), "touch *.o", touch, 1))
			a.touch("late")
			a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}, a.dir+"/app")
			a.waitLog("building")
			time.Sleep(500 * time.Millisecond)
			replace(t, a.dir+"/main.cpp", `"v1"`, `"v2"`)
			os.Remove(filepath.Join(a.dir, "late"))
			a.waitLog("a file was saved during the build")
			a.waitLog("watching")
			a.want(a.next(), "label", "v2")
		})
	}
}

// startNew has a build under way that takes 2 seconds more after it has compiled
// new.cpp, which hcc didn't know before.
func startNew(t *testing.T, listed bool, header string) (a *app, from, scaled int) {
	t.Helper()
	a = build(t, "app")
	a.builds("new.cpp")
	command := strings.Join(a.command("new.cpp").Arguments, " ")
	script := strings.Replace(a.text("build.sh"), " new.cpp.o ", " $(ls new.cpp.o 2> /dev/null) ", 1)
	a.write("build.sh", strings.Replace(script, "\n"+command, "\n[ ! -e before ] || . ./before\n[ new.cpp.o -nt new.cpp ] || [ ! -e new.cpp ] || "+command, 1))
	a.startBuild()
	scaled = a.next().num("scaled")
	a.touch("slow")
	a.touch("late")
	from = len(a.snapshot(&a.log))
	a.edit("other.cpp", "int other_scaled() { return scale(7);", "int more();\nint other_scaled() { return scale(7) + more();")
	a.waitLogFrom(from, "building")
	a.write("new.h", header)
	a.write("new.cpp", "#include \"new.h\"\nint more() { return MORE; }\n")
	if listed {
		a.list("new.cpp")
	}
	os.Remove(filepath.Join(a.dir, "slow"))
	a.poll("the compile", func() bool { return a.has("new.cpp.o") })
	time.Sleep(300 * time.Millisecond)
	return a, from, scaled
}

func (a *app) scales(to int) {
	a.t.Helper()
	a.poll("scaled="+strconv.Itoa(to), func() bool { return a.next().num("scaled") == to })
}

func TestSaveNewDuringBuild(t *testing.T) {
	t.Parallel()
	const header = "#define MORE 1\n"
	for _, saved := range []string{"new.cpp", "new.h"} {
		for i := range 4 {
			listed, later := i&1 > 0, i&2 > 0 // is the object file newer than the save?
			t.Run(fmt.Sprintf("%s listed %v later %v", saved, listed, later), func(t *testing.T) {
				t.Parallel()
				a, from, scaled := startNew(t, listed, header)
				if !later {
					os.Remove(filepath.Join(a.dir, "late"))
				}
				if saved == "new.cpp" {
					replace(t, a.dir+"/new.cpp", "return MORE;", "return 100 * MORE;")
				} else {
					replace(t, a.dir+"/new.h", "1", "100")
				}
				a.waitLogFrom(from, "● restarted")
				os.Remove(filepath.Join(a.dir, "late"))
				if !listed {
					a.next()
					a.list("new.cpp")
					a.waitLogFrom(from, "the program was built from new.cpp before compile_commands.json had it")
				}
				a.scales(scaled + 100)
				time.Sleep(500 * time.Millisecond)
				a.patched(a.edit("new.cpp", "MORE;", "MORE + 5;"), "more()")
				a.want(a.next(), "scaled", strconv.Itoa(scaled+105))
				if n := strings.Count(a.since(from), "building"); n != 2 {
					t.Errorf("%d builds: %s", n, a.since(from))
				}
			})
		}
	}
}

// Without -build, hcc can't know whether the program has the file as it is.
func TestListedLate(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.unlist("other.cpp")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	st := a.next()
	const why = "the program was built from other.cpp before compile_commands.json had it"
	contains(t, a.hears(func() { a.list("other.cpp") }), why)
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	contains(t, a.hears(func() { replace(t, a.dir+"/other.cpp", "return scale(7);", "return scale(8);") }), "not patched, a restart is needed", why)
	a.want(a.next(), "pid", st["pid"], "label", "v2", "scaled", st["scaled"])
}

// Only the build writes this new file, but each time.
func TestBuildWritesNewFile(t *testing.T) {
	t.Parallel()
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprint(listed), func(t *testing.T) {
			t.Parallel()
			a, from, scaled := startNew(t, listed, "#define MORE 1\n")
			os.Remove(filepath.Join(a.dir, "late"))
			a.write("before", "echo '#define MORE 1' > new.h; echo \"#include \\\"new.h\\\"\nint more() { return MORE; } // $(date +%N)\" > new.cpp; rm -f new.cpp.o\n")
			replace(t, a.dir+"/new.cpp", "MORE;", "MORE ;")
			a.waitLogFrom(from, "● restarted")
			if !listed {
				a.next()
				a.list("new.cpp")
				a.waitLogFrom(from, "the program was built from new.cpp before compile_commands.json had it")
			}
			a.waitLogFrom(a.after(from, "during every build"), "● restarted")
			a.scales(scaled + 1)
			n := a.logged("building")
			time.Sleep(2 * time.Second)
			if now := a.logged("building"); now != n || n > 5 {
				t.Errorf("%d builds, and %d later: %s", n, now, a.since(from))
			}
			a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
		})
	}
}

// The build makes a header, which isn't a save.
func TestBuildGenerates(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.write("label.in", "g1")
	a.write("main.cpp", "#include \"label.h\"\n"+strings.Replace(a.text("main.cpp"), `"v1"`, "LABEL", 1))
	a.write("build.sh", strings.Replace(a.text("build.sh"), "\n[ ! -e slow", `
[ label.h -nt label.in ] || { sleep 0.1; printf '// Made from label.in, DO NOT EDIT.\n#define LABEL "%s"\n' $(cat label.in) > label.h; }
[ ! -e slow`, 1))
	a.startBuild()
	first := a.next()
	a.want(first, "label", "g1")
	a.write("label.in", "g2")
	second := a.restarted(first, "app.h", "int a, b;", "int a, b, c;")
	a.want(second, "label", "g2")
	a.patched(a.edit("main.cpp", "total += x;", "total += x * 3;"), "step(int)")
	a.want(a.next(), "label", "g2", "pid", second["pid"])
	if n := a.logged("building"); n != 2 {
		t.Errorf("%d builds for a start and a restart", n)
	}
}

func TestBuildWritesHeader(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"HOTCRAFT_RESTART=build"}
	script, err := os.ReadFile(a.dir + "/build.sh")
	if err != nil {
		t.Fatal(err)
	}
	script = []byte(strings.Replace(string(script), "\n[ ! -e slow", "\nsleep 0.1; echo >> app.h\n[ ! -e slow", 1))
	if err := os.WriteFile(a.dir+"/build.sh", script, 0o644); err != nil {
		t.Fatal(err)
	}
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}, a.dir+"/app")
	a.waitLog("a file was saved during the build")
	a.waitLog("app.h changes during every build")
	a.waitLog("watching")

	known := func(times int) {
		t.Helper()
		a.poll("hotcraft to know what the program was built from", func() bool {
			return strings.Count(strings.Join(a.snapshot(&a.fast), "\n"), "compiled every file once") == times
		})
	}
	known(1)
	from := len(a.snapshot(&a.log))
	now := a.restarted(a.next(), "app.h", "int a, b;", "int a, b, c;")
	said := strings.Join(a.snapshot(&a.log)[from:], "\n")
	if n := strings.Count(said, "building"); n != 2 || !strings.Contains(said, "app.h changes during every build") {
		t.Errorf("%d builds: %s", n, said)
	}
	known(2)
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "pid", now["pid"])
}

func TestFailingBuildWritesHeader(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.write("build.sh", strings.Replace(a.text("build.sh"), "\n[ ! -e slow", "\necho built >> builds; [ ! -e broken ] || { echo >> app.h; exit 3; }\n[ ! -e slow", 1))
	a.startBuild()
	a.touch("broken")
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	a.waitLogFrom(from, "app.h changes during every build")
	a.waitLogFrom(from, "the build failed")
	n := a.count("builds", "built")
	time.Sleep(time.Second)
	if now := a.count("builds", "built"); now != n || n > 8 {
		t.Errorf("%d builds, and %d a second later", n, now)
	}
}

func TestEndDuringBuild(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		sig  syscall.Signal
		to   func(a *app) int
		code int
	}{
		{"the program ends", syscall.SIGINT, func(a *app) int { return a.next().num("pid") }, 130},
		{"hotcraft is stopped", syscall.SIGTERM, func(a *app) int { return a.cmd.Process.Pid }, 143},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := startRebuild(t, "app")
			a.touch("slow")
			from := len(a.snapshot(&a.log))
			a.edit("app.h", "int a, b;", "int a, b, c;")
			a.waitLogFrom(from, "building")
			syscall.Kill(c.to(a), c.sig)
			a.ends(c.code)
		})
	}
}

func TestStubborn(t *testing.T) {
	t.Setenv("STUBBORN", "1")
	a := startRebuild(t, "app")
	before := a.next()
	a.restarted(before, "app.h", "int a, b;", "int a, b, c;")
	a.waitLog("the program didn't end within 3s, so it was killed")
	pid, _ := strconv.Atoi(a.next()["pid"])
	syscall.Kill(pid, syscall.SIGKILL)
	a.ends(137)
}

// hotcraft builds the program first, if it's told how.
func TestFirstBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	os.Remove(filepath.Join(a.dir, "app"))
	a.start("", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2")
}

// Two files are saved together and one has a mistake. The other's change must
// arrive with the fix.
func TestMistakeBesideChange(t *testing.T) {
	t.Parallel()
	a := start(t)
	before := a.next()
	from := len(a.snapshot(&a.log))
	replace := func(file, old, new string) {
		p := filepath.Join(a.dir, file)
		b, _ := os.ReadFile(p)
		if strings.Count(string(b), old) != 1 {
			t.Fatalf("%q is not in %s once", old, file)
		}
		os.WriteFile(p, []byte(strings.Replace(string(b), old, new, 1)), 0o644)
	}
	replace("app.h", "return x * 1; }", "return x * 1 }")
	a.waitLogFrom(from, "compile error")
	from = len(a.snapshot(&a.log))
	// other.cpp doesn't compile either, because of app.h, but util.c does.
	replace("util.c", `return "`, `return "new `)
	line := a.waitLogFrom(from, "hcc ")
	if !strings.Contains(line, "patched c_name") {
		t.Errorf("a mistake elsewhere kept util.c from being patched: %s", line)
	}
	from = len(a.snapshot(&a.log))
	replace("main.cpp", `"v1"`, `"v2"`)
	a.waitLogFrom(from, "compile error")
	from = len(a.snapshot(&a.log))
	replace("app.h", "return x * 1 }", "return x * 1; }")
	line = a.waitLogFrom(from, "hcc ")
	if !strings.Contains(line, "patched label()") {
		t.Errorf("the change made meanwhile was forgotten: %s", line)
	}
	a.want(a.next(), "label", "v2", "pid", before["pid"])
}
