package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// script writes a script that starts the program, and returns its path.
func (a *app) script(text string) string {
	a.t.Helper()
	shell := "/bin/sh"
	if runtime.GOOS == "darwin" {
		if shell = "/opt/homebrew/bin/bash"; exec.Command(shell, "-c", "true").Run() != nil {
			a.t.Skip("macOS's own shells don't pass the agent on, and Homebrew's bash isn't here")
		}
	}
	path := filepath.Join(a.dir, "run.sh")
	if err := os.WriteFile(path, []byte("#!"+shell+"\ncd '"+a.dir+"'\n"+text+"\n"), 0o755); err != nil {
		a.t.Fatal(err)
	}
	return path
}

// startScript starts a program by a script.
func startScript(t *testing.T, flags []string, text string) *app {
	t.Helper()
	a := build(t, "app")
	a.launch(os.Getenv("HOTCRAFT_FAST"), append([]string{"-p", a.dir, "-exe", filepath.Join(a.dir, "app")}, flags...), a.script(text))
	return a
}

// watched returns the pid that hotcraft says it edits.
func (a *app) watched(from int, text string) string {
	a.t.Helper()
	_, pid, _ := strings.Cut(a.waitLogFrom(from, text), "pid ")
	return strings.FieldsFunc(pid, func(r rune) bool { return r < '0' || r > '9' })[0]
}

// alive reports whether a process runs. One that has ended stays in the list
// until its parent asks for it, which init can take a while for.
func alive(pid int) bool {
	state, err := exec.Command("ps", "-o", "stat=", "-p", itoa(pid)).Output()
	return err == nil && !strings.HasPrefix(string(state), "Z")
}

func gone(t *testing.T, pid int) {
	t.Helper()
	for end := time.Now().Add(wait()); alive(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("process %d still runs", pid)
		}
	}
}

func TestScript(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "cp app other; TICKS=3 ./other; echo $(uname -s | tr a-z A-Z)\n(./app 2)\nexit 7")
	pid := a.watched(0, "watching")
	st := a.next()
	a.want(st, "pid", pid, "label", "v1")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	now := a.next()
	a.want(now, "pid", pid, "label", "v2")
	if now.num("calls") != now.num("tick") {
		t.Errorf("state was lost: %v", now)
	}
	a.says("status", pid, "app\n", "running")
	syscall.Kill(st.num("pid"), syscall.SIGTERM)
	a.ends(7)
}

func TestScriptStop(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app\nsleep 1000")
	a.waitLog("watching")
	pid := a.next().num("pid")
	a.cmd.Process.Signal(sigterm)
	a.ends(128 + int(sigterm))
	gone(t, pid)
}

// The command goes on without the program, and starts it again later. The
// patches come back then.
func TestScriptAgain(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app\nsleep 2\n./app")
	first := a.watched(0, "watching")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	st := a.next()
	a.want(st, "pid", first, "label", "v2")
	syscall.Kill(st.num("pid"), syscall.SIGTERM)
	a.waitLog("the program ended")
	from := len(a.snapshot(&a.log))
	a.save(filepath.Join(a.dir, "other.cpp"), strings.Replace(a.text("other.cpp"), "return scale(7)", "return 1000 + scale(7)", 1))
	second := a.watched(from, "started the program again")
	a.waitLogFrom(from, "✓ patched")
	st = a.next()
	a.want(st, "pid", second, "label", "v2")
	if st.num("scaled") < 1000 {
		t.Errorf("a save before the program came was lost: %v", st)
	}
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "pid", second, "label", "v3")
}

// The program ends and starts again before hcc has compiled its files once.
func TestScriptAgainEarly(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalled()
	a.launch("off", []string{"-p", a.dir, "-exe", filepath.Join(a.dir, "app")}, a.script("./app\n./app\n./app"))
	a.watched(0, "watching")
	pid := ""
	for range 2 {
		from := len(a.snapshot(&a.log))
		syscall.Kill(a.next().num("pid"), syscall.SIGTERM)
		pid = a.watched(from, "started the program again")
	}
	a.patched(a.early("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "pid", pid, "label", "v2")
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "pid", pid, "label", "v3")
}

// All kinds of changes come back.
func TestScriptAgainWith(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		build func(t *testing.T) *app
		do    func(a *app)
		is    func(a *app)
	}{
		{"libraries", buildLibs, func(a *app) {
			a.patched(a.edit("engine.cpp", "side * side", "side * side + 1"), "Square::area() const")
			a.loads(true)
			a.patched(a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2"), "plugin_tick")
		}, func(a *app) {
			a.poll("the changes", func() bool { st := a.next(); return st["area"] == "10" && st.num("plugin")%10 == 2 })
			a.patched(a.edit("engine.cpp", "side * side + 1", "side * side + 2"), "Square::area() const")
			a.want(a.next(), "area", "11")
		}},
		{"a new file", func(t *testing.T) *app { return build(t, "files") }, func(a *app) {
			a.quiet(func() {
				a.write("new.h", newHeader)
				a.write("new.cpp", newFile)
			})
			a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
		}, func(a *app) {
			a.poll("the changes", func() bool { return a.next().num("extra") >= 1000 })
			a.patched(a.edit("new.cpp", "add(x)", "add(x) + 1"), "from_new_file(int)")
			a.counts("extra", 3)
		}},
		{"optimised files", func(t *testing.T) *app {
			return buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2", "-DFLAG=bool"} })
		}, func(a *app) {
			a.switched("deoptimize", "work.cpp")
			a.patched(a.edit("work.h", "clamp(x) * 1", "clamp(x) * 2"), "percent(int)", "*")
			a.want(a.next(), "percent", "100/100", "how", "plain/plain")
		}, func(a *app) {
			a.poll("the changes", func() bool { return a.next()["percent"] == "100/100" })
			a.waitLog("work.cpp: with the usual optimisation again")
			a.want(a.next(), "how", "fast/fast")
			a.switched("deoptimize", "work.cpp")
			a.want(a.next(), "percent", "100/100", "how", "plain/plain")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := c.build(t)
			program := "./app '" + a.dir + "'\n"
			a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-exe", filepath.Join(a.dir, "app")}, a.script(program+program))
			first := a.watched(0, "watching")
			c.do(a)
			st := a.next()
			a.want(st, "pid", first)
			from := len(a.snapshot(&a.log))
			syscall.Kill(st.num("pid"), syscall.SIGTERM)
			second := a.watched(from, "started the program again")
			a.waitLogFrom(from, "✓ patched")
			c.is(a)
			a.want(a.next(), "pid", second)
		})
	}
}

// While hcc is paused, the program gets the earlier patches back, but no save
// that waits.
func TestScriptManual(t *testing.T) {
	t.Parallel()
	a := startScript(t, []string{"-manual"}, "./app\n./app\n./app")
	a.watched(0, "watching")
	again := func(text string) {
		t.Helper()
		from := len(a.snapshot(&a.log))
		syscall.Kill(a.next().num("pid"), syscall.SIGTERM)
		a.watched(from, "started the program again")
		a.waitLogFrom(from, text)
	}
	a.change("main.cpp", `"v1"`, `"v2"`)
	a.waits("main.cpp")
	a.says("patch", "patched ", "label()")
	a.want(a.next(), "label", "v2")
	again("✓ patched label()")
	a.want(a.next(), "label", "v2")
	a.change("main.cpp", `"v2"`, `"v3"`)
	a.waits("main.cpp")
	again("without the earlier changes")
	a.waits("main.cpp")
	a.want(a.next(), "label", "v1")
	a.says("patch", "patched ", "label()")
	a.want(a.next(), "label", "v3")
}

// Without a build, hcc restart runs the script again and brings the changes.
func TestScriptRestart(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app")
	first := a.watched(0, "watching")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	from := len(a.snapshot(&a.log))
	a.says("restart", "waiting for")
	second := a.watched(from, "● restarted")
	a.waitLogFrom(from, "✓ patched label()")
	if first == second {
		t.Errorf("pid %s still runs", first)
	}
	a.want(a.next(), "pid", second, "label", "v2")
}

func TestScriptBackground(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app &")
	pid := a.watched(0, "watching")
	time.Sleep(1500 * time.Millisecond)
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	st := a.next()
	a.want(st, "pid", pid, "label", "v2")
	a.cmd.Process.Signal(sigterm)
	a.ends(0)
	gone(t, st.num("pid"))
}

// The script builds the program each time that it starts it.
func TestScriptBuilds(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "while sh build.sh; do ./app; done")
	first := a.watched(0, "watching")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	st := a.next()
	a.want(st, "pid", first, "label", "v2")
	from := len(a.snapshot(&a.log))
	syscall.Kill(st.num("pid"), syscall.SIGTERM)
	second := a.watched(from, "started the program again")
	a.want(a.next(), "pid", second, "label", "v2")
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "pid", second, "label", "v3")
}

// The build has the save that waits, so taking the save back is a change.
func TestScriptManualBuild(t *testing.T) {
	t.Parallel()
	a := startScript(t, []string{"-manual"}, "while sh build.sh; do ./app; done")
	a.watched(0, "watching")
	a.waits()
	a.change("main.cpp", `"v1"`, `"v2"`)
	a.waits("main.cpp")
	from := len(a.snapshot(&a.log))
	syscall.Kill(a.next().num("pid"), syscall.SIGTERM)
	a.watched(from, "started the program again")
	a.want(a.next(), "label", "v2")
	a.change("main.cpp", `"v2"`, `"v1"`)
	a.waits("main.cpp")
	a.says("patch", "patched ", "label()")
	a.want(a.next(), "label", "v1")
}

func TestScriptTwice(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app > /dev/null &\n./app > /dev/null &\nwait")
	edited, other := a.watched(0, "watching"), a.watched(0, "too, but hcc edits only")
	if edited == other {
		t.Errorf("pid %s is both", edited)
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
}

func TestScriptRestarts(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-exe", filepath.Join(a.dir, "app"), "-build", "sh '" + a.dir + "/build.sh'"}, a.script("./app\n"))
	a.waitLog("watching")
	first := a.next()
	second := a.restarted(first, "app.h", "int a, b;", "int a, b, c;")

	const damage = `free((char *)calloc(8, 8) + 8); return "v2"` // in the heap, so it can't go on
	a.edit("main.cpp", `return "v1"`, damage)
	a.waitLog("the program crashed (aborted)")
	gone(t, second.num("pid"))
	from := len(a.snapshot(&a.log))
	a.edit("main.cpp", damage, `return "v3"`)
	third := a.watched(from, "● restarted")
	a.want(a.next(), "pid", third, "label", "v3")

	from = len(a.snapshot(&a.log))
	a.says("restart", "waiting for")
	a.want(a.next(), "pid", a.watched(from, "● restarted"), "label", "v3")
}

// fails waits for hotcraft to give up, and checks what it says.
func (a *app) fails(why string) {
	a.t.Helper()
	a.ends(1)
	if log := strings.Join(a.snapshot(&a.log), "\n"); !strings.Contains(log, why) {
		a.t.Errorf("hotcraft didn't say %q: %s", why, log)
	}
}

func TestScriptUnnamed(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.launch("off", []string{"-p", a.dir}, a.script("./app"))
	a.fails("is a script. Name the program that it starts with -exe")
}

func TestScriptWithoutProgram(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "env -i TICKS=2 ./app")
	a.waitLog("ended without starting " + filepath.Join(a.dir, "app"))
	a.ends(0)
}

func TestStatic(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("there are no static programs")
	}
	t.Parallel()
	a := build(t, "app")
	a.sh("sh", "-c", fmt.Sprintf("%s -static -pthread -o app *.o", env("CXX", "c++")))
	a.launch("off", []string{"-p", a.dir}, filepath.Join(a.dir, "app"))
	a.fails("is statically linked, so it can't load hotcraft's agent. Link it without -static")
}

// The program's own numbers mean other processes outside of its namespace.
func TestScriptNamespace(t *testing.T) {
	if exec.Command("unshare", "-r", "--fork", "--pid", "true").Run() != nil {
		t.Skip("PID namespaces aren't allowed here")
	}
	t.Parallel()
	a := startScript(t, nil, "unshare -r --fork --pid ./app")
	a.waitLog("runs in a PID namespace of its own")
	a.want(a.next(), "label", "v1")
}
