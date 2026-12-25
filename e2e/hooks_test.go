package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func framesOptions(t *testing.T, more ...string) func(string) []string {
	include, err := filepath.Abs("../include")
	if err != nil {
		t.Fatal(err)
	}
	return func(string) []string { return append([]string{"-g", "-O0", "-I" + include}, more...) }
}

func startFrames(t *testing.T, options ...string) *app {
	t.Helper()
	a := buildWith(t, "frames", framesOptions(t, options...))
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	return a
}

// TestFrames changes two functions in every save. A round of the program
// calls them all the time until it calls hotcraft_frame(), and must see no
// change.
func TestFrames(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	for i := 1; i < 12; i++ {
		was, is := "int first() { return "+itoa(i)+";", "int first() { return "+itoa(i+1)+";"
		a.patched(a.edit("main.cpp", was, is), "first()")
		a.patched(a.edit("other.cpp", "return "+itoa(i), "return "+itoa(i+1)), "second()")
	}
	st := a.next()
	a.want(st, "first", "12", "second", "12", "torn", "0")
	if n := strings.Count(st["trace"], ";"); n != 22 {
		t.Errorf("the hooks ran %d times for 22 saves", n)
	}
}

func (a *app) trace(want string) {
	a.t.Helper()
	was := ""
	for _, l := range a.snapshot(&a.out) {
		was = parse(l)["trace"]
	}
	if !strings.HasSuffix(was, want) {
		a.t.Errorf("the hooks said %q, want %q at the end", was, want)
	}
}

func TestHooks(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	a.patched(a.edit("main.cpp", "return 1;", "return 2;"), "first()")
	a.next()
	a.trace("a_other,b_main:1:frame,b_main:2:1:first(),c_other:1:frame;")

	// A hook that changes: the old one runs before the patch, the new one after.
	a.patched(a.edit("main.cpp", `say("b_main:%d:%s,", first(), place())`, `say("B_main:%s,", place())`), "hotcraft_before_b_main")
	a.patched(a.edit("other.cpp", `say("c_other:`, `say("C_other:`), "hotcraft_after_c_other")
	a.next()
	a.trace("b_main:2:frame,b_main:2:1:hotcraft_before_b_main,c_other:1:frame;a_other,B_main:frame,b_main:2:1:hotcraft_after_c_other,C_other:1:frame;")

	// A new hook runs after the save that brings it, and before the next one.
	said := a.edit("other.cpp", "return 1;", "return 5;", "// EXTRA", `HOTCRAFT_BEFORE_PATCH(z) { say("z,"); }
HOTCRAFT_AFTER_PATCH(z) { say("z:%d;", second()); }`)
	a.patched(said, "second()")
	if !strings.Contains(said, "added the hook z") {
		t.Errorf("nothing about the new hook: %s", said)
	}
	a.next()
	a.trace("a_other,B_main:frame,b_main:2:1:second(),C_other:5:frame;z:5;")
	a.patched(a.edit("other.cpp", "return 5;", "return 6;"), "second()")
	a.next()
	a.trace("a_other,B_main:frame,z,b_main:2:1:second(),C_other:6:frame;z:6;")

	// Only a hook, and gone again.
	said = a.edit("main.cpp", "// EXTRA", `HOTCRAFT_AFTER_PATCH(d) { say("d;"); }`)
	if !strings.Contains(said, "added the hook d") || strings.Contains(said, "patched") {
		t.Errorf("a new hook: %s", said)
	}
	a.patched(a.edit("main.cpp", "return 2;", "return 3;"), "first()")
	a.next()
	a.trace("C_other:6:frame;d;z:6;")
	said = a.edit("main.cpp", `HOTCRAFT_AFTER_PATCH(d) { say("d;"); }`, "")
	if !strings.Contains(said, "removed the hook d") {
		t.Errorf("a hook that is gone: %s", said)
	}
	a.patched(a.edit("main.cpp", "return 3;", "return 4;"), "first()")
	a.next()
	a.trace("b_main:4:1:first(),C_other:6:frame;z:6;")

	// No function changed, and nothing else happened.
	n := len(a.next()["trace"])
	a.edit("main.cpp", "static bool inside;", "static bool inside;\n")
	a.edit("main.cpp", "return 4;", "return 4")
	if st := a.next(); len(st["trace"]) != n || st["torn"] != "0" {
		t.Errorf("hooks ran without a patch: %v", st)
	}
}

// Without hotcraft_frame(), the hooks run on a thread of their own.
// A hook that the build didn't have is there after a restart too.
func TestHooksAlong(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	first := a.next()
	a.edit("other.cpp", "// EXTRA", `HOTCRAFT_AFTER_PATCH(z) { say("z:%d;", second()); }`)
	a.waitLog("added the hook z")
	a.cmd.Process.Signal(syscall.SIGQUIT)
	a.waitLog("● restarted")
	second := a.next()
	if second["pid"] == first["pid"] {
		t.Errorf("still the old process: %v", second)
	}
	a.patched(a.edit("other.cpp", "return 1;", "return 2;"), "second()")
	a.want(a.next(), "pid", second["pid"], "second", "2")
	a.trace("a_other,b_main:1:frame,b_main:1:1:second(),c_other:2:frame;z:2;")
}

func TestHooksWithoutFrames(t *testing.T) {
	t.Parallel()
	a := startFrames(t, "-DNO_FRAMES")
	a.patched(a.edit("main.cpp", "return 1;", "return 2;"), "first()")
	a.next()
	a.trace("a_other,b_main:1:own,b_main:2:1:first(),c_other:1:own;")
	a.patched(a.edit("other.cpp", "return 1;", "return 2;"), "second()")
	a.next()
	a.trace("a_other,b_main:2:own,b_main:2:1:second(),c_other:2:own;")

	// The call can come with a save. The next one waits for it.
	a.edit("main.cpp", "static void round(int tick) {", "static void round(int tick) {\n\tinside = true;\n\thotcraft_frame();\n\tinside = false;")
	a.patched(a.edit("other.cpp", "return 2;", "return 3;"), "second()")
	a.next()
	a.trace("a_other,b_main:2:frame,b_main:2:1:second(),c_other:3:frame;")
}

func TestNoFrame(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	a.touch("pause")
	a.next()
	if said := a.edit("main.cpp", "return 1;", "return 2;"); !strings.Contains(said, "waiting for hotcraft_frame()") || strings.Contains(said, "patched") && !strings.Contains(said, "only patched") {
		t.Errorf("the program doesn't call it: %s", said)
	}
	a.want(a.next(), "first", "1")
	if said := a.edit("other.cpp", "return 1;", "return 2;"); !strings.Contains(said, "waiting for hotcraft_frame()") {
		t.Errorf("a second save: %s", said)
	}
	if said := a.edit("other.cpp", "return 2;", "return 2"); !strings.Contains(said, "compile error") {
		t.Errorf("a mistake: %s", said)
	}
	if said := a.edit("other.cpp", "return 2", "return 3;"); !strings.Contains(said, "waiting for hotcraft_frame()") {
		t.Errorf("a fourth save: %s", said)
	}
	// Another process isn't held, though it calls hotcraft_frame().
	a.touch("fork")
	a.poll("the fork to end", func() bool { return a.next()["forked"] == "7" })
	a.want(a.next(), "first", "1", "second", "1")
	from := len(a.snapshot(&a.log))
	os.Remove(filepath.Join(a.dir, "pause"))
	a.waitLogFrom(from, "✓ patched first(), second()")
	a.want(a.next(), "first", "2", "second", "3", "torn", "0")
	a.patched(a.edit("other.cpp", "return 3;", "return 4;"), "second()")
}

// Neither does a program that ends wait in hotcraft_frame().
func TestEndsHolding(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "frames", framesOptions(t))
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startBuild(a.dir)
	for _, end := range []string{"restart", "signal"} {
		a.touch("pause")
		a.next()
		b, _ := os.ReadFile(filepath.Join(a.dir, "main.cpp"))
		from := len(a.snapshot(&a.log))
		a.save(filepath.Join(a.dir, "main.cpp"), strings.Replace(string(b), "int first() { return ", "int first() { return 1", 1))
		a.waitLogFrom(from, "waiting for hotcraft_frame()")
		if end == "restart" {
			a.restart()
		} else {
			a.cmd.Process.Signal(syscall.SIGTERM)
			a.ends(3)
		}
	}
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "killed") {
		t.Errorf("it waited:\n%s", log)
	}
}

// A program goes on when hotcraft is killed while it waits for a frame.
func TestKilledHolding(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	pid := a.next().num("pid")
	defer syscall.Kill(pid, syscall.SIGKILL)
	a.touch("pause")
	a.next()
	a.edit("main.cpp", "return 1;", "return 2;")
	a.cmd.Process.Kill()
	os.Remove(filepath.Join(a.dir, "pause"))
	time.Sleep(200 * time.Millisecond)
	st := a.next()
	a.want(st, "first", "1")
	syscall.Kill(pid, syscall.SIGKILL)
}

// The hooks after a patch run although hotcraft is killed while a hook runs.
func TestKilledInHook(t *testing.T) {
	t.Parallel()
	for option, place := range map[string]string{"-DFRAMES": "frame", "-DNO_FRAMES": "own"} {
		for hook, want := range map[string]string{
			"before": "b_main:1:" + place + ",k,b_main:1:1:first(),c_other:1:" + place + ";k:1:1,l:1:1;",
			"after":  "b_main:1:" + place + ",k,b_main:2:1:first(),c_other:1:" + place + ";k:0:2,l:0:2;",
		} {
			a := startFrames(t, option, "-DSLOW")
			pid := a.next().num("pid")
			t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
			a.touch(hook)
			b, _ := os.ReadFile(filepath.Join(a.dir, "main.cpp"))
			a.save(filepath.Join(a.dir, "main.cpp"), strings.Replace(string(b), "return 1;", "return 2;", 1))
			running := filepath.Join(a.dir, "running")
			a.poll("the hook to run", func() bool { _, err := os.Stat(running); return err == nil })
			a.cmd.Process.Kill()
			os.Remove(running)
			a.poll("the other hooks to run", func() bool {
				return strings.HasSuffix(a.next()["trace"], ";") && strings.Contains(a.next()["trace"], "l:")
			})
			a.trace(want)
			a.next()
		}
	}
}

func TestHookHangs(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	const quick, slow = `say("a_other,");`, `while (access("hang", F_OK) == 0) usleep(1000); say("A_other,");`
	a.patched(a.edit("other.cpp", quick, slow), "hotcraft_before_a_other")
	a.touch("hang")
	if said := a.edit("other.cpp", "return 1;", "return 2;"); !strings.Contains(said, "the hook a_other hasn't returned after 5s, so nothing was patched") {
		t.Errorf("a hook that hangs: %s", said)
	}
	if said := a.edit("other.cpp", "return 2;", "return 3;"); !strings.Contains(said, "the hook a_other is still running") {
		t.Errorf("a save while it hangs: %s", said)
	}
	os.Remove(filepath.Join(a.dir, "hang"))
	a.want(a.next(), "second", "1")
	a.patched(a.edit("other.cpp", "return 3;", "return 4;"), "second()")
	a.want(a.next(), "second", "4", "torn", "0")

	// One that runs after the patch can't take it back.
	a.edit("other.cpp", `say("c_other:`, `while (access("later", F_OK) == 0) usleep(1000); say("c_other:`)
	a.touch("later")
	said := a.edit("main.cpp", "return 1;", "return 2;")
	os.Remove(filepath.Join(a.dir, "later"))
	if a.patched(said, "first()"); !strings.Contains(said, "the hook c_other hasn't returned after 5s") {
		t.Errorf("a hook that hangs after the patch: %s", said)
	}
	a.want(a.next(), "first", "2")
}

func TestHookCrashes(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "frames", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
	first := a.next()
	a.patched(a.edit("other.cpp", `say("a_other,");`, `*(volatile int *)8 = 1;`), "hotcraft_before_a_other")
	from := len(a.snapshot(&a.log))
	a.edit("other.cpp", "return 1;", "return 2;")
	a.waitLogFrom(from, "the program ended in the hook a_other")
	a.waitLogFrom(from, "the program crashed")
	a.edit("other.cpp", `*(volatile int *)8 = 1;`, `say("a_other,");`)
	a.waitLogFrom(from, "● restarted")
	st := a.next()
	a.want(st, "second", "2", "trace", "")
	if st["pid"] == first["pid"] {
		t.Error("still the old process")
	}
}

// The header has to compile anywhere, and do nothing without hotcraft.
func TestHeaderAlone(t *testing.T) {
	t.Parallel()
	include, _ := filepath.Abs("../include")
	dir := t.TempDir()
	const text = `#include "hotcraft.h"
#include "hotcraft.h"
static int ran;
struct hero { int x; };
HOTCRAFT_CARRIES(struct hero);
HOTCRAFT_BEFORE_PATCH(one) { ran += hotcraft_changed(patch, "hero"); }
HOTCRAFT_AFTER_PATCH(one) { ran += patch->count; }
int main(void) { hotcraft_frame(); return ran; }
`
	const more = `#include "hotcraft.h"
HOTCRAFT_AFTER_PATCH(two) { (void)patch->functions; }
`
	for _, c := range []struct{ cc, std, ext string }{
		{env("CC", "cc"), "-std=c99", ".c"}, {env("CC", "cc"), "-std=c17", ".c"},
		{env("CXX", "c++"), "-std=c++11", ".cpp"}, {env("CXX", "c++"), "-std=c++20", ".cpp"},
	} {
		for _, o := range []string{"-O0", "-O2"} {
			exe := filepath.Join(dir, "x")
			args := []string{c.std, o, "-Wall", "-Wextra", "-pedantic", "-Werror", "-I" + include, "-o", exe}
			for name, s := range map[string]string{"text" + c.ext: text, "more" + c.ext: more} {
				os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644)
				args = append(args, filepath.Join(dir, name))
			}
			if out, err := exec.Command(c.cc, args...).CombinedOutput(); err != nil {
				t.Errorf("%s %s %s: %v\n%s", c.cc, c.std, o, err, out)
			} else if err := exec.Command(exe).Run(); err != nil {
				t.Errorf("%s %s %s: the program ended with %v", c.cc, c.std, o, err)
			}
		}
	}
	a := buildWith(t, "frames", framesOptions(t))
	cmd := exec.Command(filepath.Join(a.dir, "app"))
	cmd.Dir, cmd.Env = a.dir, append(os.Environ(), "TICKS=20")
	out, err := cmd.Output()
	if lines := strings.Split(strings.TrimSpace(string(out)), "\n"); err != nil || !strings.HasSuffix(lines[len(lines)-1], "torn=0 forked=0 trace=") {
		t.Errorf("without hotcraft: %v\n%s", err, out)
	}
}
