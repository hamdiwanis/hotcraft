package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// change is edit without waiting for hotcraft.
func (a *app) change(file string, pairs ...string) {
	a.t.Helper()
	text := a.text(file)
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(text, pairs[i]) != 1 {
			a.t.Fatalf("%q is in %s %d times", pairs[i], file, strings.Count(text, pairs[i]))
		}
		text = strings.Replace(text, pairs[i], pairs[i+1], 1)
	}
	a.save(filepath.Join(a.dir, file), text)
}

func (a *app) failing(cmd, text string) {
	a.t.Helper()
	if out, err := a.hcc(cmd); err == nil || !strings.Contains(out, text) {
		a.t.Errorf("hcc %s: %v, %s, not %q", cmd, err, out, text)
	}
}

// waits checks which saves wait while hotcraft is paused.
func (a *app) waits(files ...string) {
	a.t.Helper()
	var want []string
	for _, f := range files {
		want = append(want, filepath.Join(a.dir, f))
	}
	if st := a.status(); !st.Paused || !slices.Equal(st.Changed, want) {
		a.t.Errorf("paused: %v, waiting: %q, want %q", st.Paused, st.Changed, want)
	}
}

func (a *app) logged(text string) int {
	return strings.Count(strings.Join(a.snapshot(&a.log), "\n"), text)
}

func TestManual(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual"})
	a.waitLog("paused: saves wait for hcc patch")
	next := a.watch()
	a.waits()
	a.says("status", "running · paused, nothing changed")
	a.says("patch", "nothing new since the last patch")

	saved := func(files ...string) {
		t.Helper()
		var names []string
		for _, f := range next("saved").Files {
			names = append(names, filepath.Base(f))
		}
		if !slices.Equal(names, files) {
			t.Errorf("saved %q, want %q", names, files)
		}
	}
	a.change("main.cpp", `"v1"`, `"v2"`)
	saved("main.cpp")
	a.change("app.h", "x * 1", "x * 2")
	saved("app.h", "main.cpp")
	a.change("util.c", `"c1"`, `"c2"`)
	saved("app.h", "main.cpp", "util.c")
	a.change("main.cpp", `"v2"`, `"v3"`)
	a.says("status", "running · paused, 3 files changed")
	a.change("util.c", `"c2"`, `"c1"`)
	saved("app.h", "main.cpp")
	a.waits("app.h", "main.cpp")
	if st := a.next(); st["label"] != "v1" || st["scaled"] != "7" {
		t.Errorf("patched while paused: %v", st)
	}
	if n := a.logged("waiting for hcc patch"); n != 1 {
		t.Errorf("%d messages about waiting saves", n)
	}

	a.says("patch", "patched ", "label()", "scale(int)")
	a.want(a.next(), "label", "v3", "scaled", "14")
	next("patched")
	saved()
	a.waits()
	if n := a.logged("✓ patched"); n != 1 {
		t.Errorf("%d patches", n)
	}

	now := time.Now()
	os.Chtimes(filepath.Join(a.dir, "main.cpp"), now, now)
	a.waits()
	a.change("main.cpp", `"v3"`, `nothing`)
	a.failing("patch", "nothing")
	a.failing("patch", "compile error")
	a.waits()
	a.change("main.cpp", "nothing", `"v3"`)
	a.waits("main.cpp")
	a.says("patch", "no function changed")

	a.change("main.cpp", `"v3"`, `"v4"`)
	a.waits("main.cpp")
	from := len(a.snapshot(&a.log))
	a.says("resume", "every save is patched again")
	a.waitLogFrom(from, "✓ patched label()")
	a.patched(a.edit("util.c", `"c1"`, `"c2"`), "c_name")

	a.change("util.c", `"c2"`, `"c3"`)
	a.says("patch", "patched c_name")
	a.says("pause", "paused")
	a.change("util.c", `"c3"`, `"c4"`)
	a.waits("util.c")
	if st := a.next(); !strings.HasSuffix(st["c"], "/c3") {
		t.Errorf("patched after hcc pause: %v", st)
	}
}

func TestManualRestart(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "app", func(string) []string { return []string{"-g", "-O0"} })
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.configured(settings{"build": "sh build.sh", "manual": true})
	a.waitLog("paused: saves wait")
	first := a.next()
	a.change("app.h", "int a, b;", "int a, b, c;")
	a.waits("app.h")
	time.Sleep(300 * time.Millisecond)
	a.want(a.next(), "pid", first["pid"])

	a.says("patch", "restarted · pid ")
	a.waits()
	second := a.next()
	if second["pid"] == first["pid"] {
		t.Error("hcc patch didn't restart it")
	}

	const crash = `static int calls; return ++calls > 200 && *(volatile char *)8 ? "" : "v2";`
	from := len(a.snapshot(&a.log))
	a.change("main.cpp", `return "v1";`, crash)
	a.waitLogFrom(from, "waiting for hcc patch: main.cpp")
	next := a.watch()
	a.says("patch", "patched label()")
	next("patched")
	next("saved")
	next("crashed")
	a.waitLog("It waits. hcc patch goes on from here")
	a.says("status", "waiting after a crash; hcc patch goes on from there", "last: the program crashed")
	a.failing("patch", "It waits")
	still := func(state string) {
		t.Helper()
		n := len(a.snapshot(&a.out))
		time.Sleep(300 * time.Millisecond)
		if st := a.status(); st.State != state || len(a.snapshot(&a.out)) > n {
			t.Errorf("went on while paused: %+v", st)
		}
	}
	a.change("main.cpp", crash, `return "v3";`)
	a.waits("main.cpp")
	still("crashed")
	a.says("patch", "patched label()", "the program goes on: label() runs again")
	a.want(a.next(), "label", "v3", "pid", second["pid"])

	const heap = `free((void *)8); return "v3";`
	a.change("main.cpp", `return "v3";`, heap)
	a.says("patch", "patched label()")
	a.waitLog("hcc patch starts it again")
	a.says("status", "not running; hcc patch starts it")
	a.change("main.cpp", heap, `return "v3";`)
	a.waits("main.cpp")
	still("waiting")
	a.touch("broken")
	a.failing("patch", "the build failed (exit status 3); hcc patch tries again")
	os.Remove(filepath.Join(a.dir, "broken"))
	a.says("patch", "restarted · pid ")
	a.want(a.next(), "label", "v3")

	a.change("main.cpp", `"v3"`, `"v4"`)
	a.waits("main.cpp")
	a.says("restart", "restarted · pid ")
	a.waits()
	a.want(a.next(), "label", "v4")

	// What is asked for during a build comes after it.
	a.says("resume")
	a.touch("slow")
	was := a.next()["pid"]
	from = len(a.snapshot(&a.log))
	a.change("app.h", "int a, b, c;", "int a, b, c, d;")
	a.waitLogFrom(from, "building")
	a.says("patch", "restarted · pid ")
	from = len(a.snapshot(&a.log))
	a.change("app.h", "int a, b, c, d;", "int a, b;")
	a.waitLogFrom(from, "building")
	a.says("pause", "paused")
	a.waitLogFrom(from, "· paused")
	log := strings.Join(a.snapshot(&a.log)[from:], "\n")
	if !strings.Contains(log, "● restarted") || strings.Index(log, "● restarted") > strings.Index(log, "· paused") {
		t.Errorf("paused before the restart: %s", log)
	}
	if a.next()["pid"] == was {
		t.Error("not restarted")
	}
}

// What a restart that is refused would have brought still waits.
func TestManualRefusedRestart(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
	a.says("pause", "paused")
	a.change("other.cpp", "scale(shape.side)", "scale(8)")
	a.waits("other.cpp")
	a.failing("restart", "new.cpp is new, and the build doesn't have it")
	a.waits("other.cpp")
	a.says("patch", "patched other_scaled()")
	a.want(a.next(), "scaled", "8", "pid", first["pid"])
	a.waits()
}

// Old code that doesn't return would need a restart, which has to wait too.
func TestManualLoop(t *testing.T) {
	t.Parallel()
	a := build(t, "loops")
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual", "-build", "sh '" + a.dir + "/build.sh'"})
	first := a.see("runs", "1")
	a.change("main.cpp", "running = 1;", "running = 2;")
	a.says("patch", "patched run()")
	a.waitLog("a restart is needed: type hcc restart")
	time.Sleep(time.Second)
	a.want(a.next(), "pid", first["pid"], "runs", "1")

	from := len(a.snapshot(&a.log))
	a.says("resume")
	second := a.loops(from, first, "run()")
	a.see("runs", "2")
	a.says("pause", "paused")
	a.change("main.cpp", `"v1"`, `"v2"`)
	a.waits("main.cpp")
	a.says("restart", "restarted · pid ")
	a.waits()
	if st := a.next(); st["label"] != "v2" || st["pid"] == second["pid"] {
		t.Errorf("hcc restart left the saves out: %v", st)
	}
}

func TestManualLibrary(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual", "-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
	first := a.next()
	a.change("plugin.cpp", "std::string text;", "std::string text;\n\tint more;")
	a.hcc("patch")
	from := len(a.snapshot(&a.log))
	a.loads(true)
	a.waitLogFrom(from, "↻ a library was loaded without the latest changes")
	time.Sleep(time.Second)
	a.want(a.next(), "pid", first["pid"])
	if log := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(log, "building") {
		t.Errorf("built while paused: %s", log)
	}
	a.says("restart", "restarted · pid ")
}

// A patch that waits for hotcraft_frame() doesn't take later saves along.
func TestManualFrame(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "frames", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual"}, a.dir)
	a.touch("pause")
	a.next()
	a.change("main.cpp", "return 1;", "return 2;")
	a.says("patch", "waiting for hotcraft_frame()")
	a.says("patch", "waiting for hotcraft_frame()")
	os.Remove(filepath.Join(a.dir, "pause"))
	a.waitLog("✓ patched first()")

	a.touch("pause")
	a.next()
	a.change("main.cpp", "return 2;", "return 3;")
	a.says("patch", "waiting for hotcraft_frame()")
	a.change("other.cpp", "return 1;", "return 2;")
	a.waits("main.cpp", "other.cpp")
	os.Remove(filepath.Join(a.dir, "pause"))
	a.next()
	a.next()
	a.want(a.next(), "first", "2", "second", "1")
	a.change("other.cpp", "return 2;", "return 1;")
	a.waits("main.cpp")
	a.says("patch", "patched first()")
	a.want(a.next(), "first", "3", "second", "1", "torn", "0")
	a.waits()
}

func TestManualFrameStopped(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "frames", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual"}, a.dir)
	a.touch("pause")
	pid := a.next().num("pid")
	a.change("main.cpp", "return 1;", "return 2;")
	a.says("patch", "waiting for hotcraft_frame()")
	syscall.Kill(pid, syscall.SIGSTOP)
	defer syscall.Kill(pid, syscall.SIGCONT)
	time.Sleep(200 * time.Millisecond)
	a.change("other.cpp", "return 1;", "return 2;")
	a.waits("main.cpp", "other.cpp")
	a.change("other.cpp", "return 2;", "return 1;")
	a.waits()
}

// A program or an editor gets the result as it is in the events.
func TestResult(t *testing.T) {
	t.Parallel()
	a := start(t)
	all := control.Sessions()
	hcc := all[slices.IndexFunc(all, func(s control.Session) bool { return s.PID == a.cmd.Process.Pid })]
	ask := func(cmd, kind string) (e control.Event) {
		t.Helper()
		if err := hcc.Call(cmd, nil, &e, wait()); err != nil || e.Event != kind || e.Version != 1 || e.Time == "" {
			b, _ := json.Marshal(e)
			t.Errorf("%s: %s %v, want %q", cmd, b, err, kind)
		}
		return e
	}
	ask("result", "watching")
	a.change("main.cpp", `"v1"`, `"v2"`)
	if e := ask("result", "patched"); !slices.Contains(e.Functions, "label()") {
		t.Errorf("patched %q", e.Functions)
	}
	const crash = `static int calls; return ++calls > 200 && *(volatile char *)8 ? "" : "v2";`
	a.change("main.cpp", `return "v2";`, crash)
	ask("result", "patched")
	a.waitLog("It waits")
	ask("result", "crashed")
	a.change("main.cpp", crash, `return "v2";`)
	var res struct {
		control.Event
		Then []control.Event
	}
	if err := hcc.Call("result", nil, &res, wait()); err != nil || res.Event.Event != "patched" || len(res.Then) == 0 || res.Then[0].Event != "continued" {
		t.Errorf("after the crash: %+v %v", res, err)
	}
	a.change("main.cpp", `"v2"`, `nothing`)
	if e := ask("result", "compile_error"); len(e.Errors) == 0 || e.Errors[0].File != filepath.Join(a.dir, "main.cpp") {
		t.Errorf("errors %+v", e.Errors)
	}
	ask("pause", "paused")
	ask("result", "compile_error")
	a.change("main.cpp", `nothing`, `"v3"`)
	if e := ask("result", "paused"); len(e.Files) != 1 || !strings.Contains(e.Message, "1 file changed") {
		t.Errorf("waiting %+v", e)
	}
	a.want(a.next(), "label", "v2")
	ask("patch", "patched")
	ask("result", "patched")
	ask("resume", "resumed")
	a.change("app.h", "int a, b;", "int a, b, c;")
	if e := ask("result", "refused"); !slices.Contains(e.Reasons, "the layout of Pair changed") {
		t.Errorf("reasons %q", e.Reasons)
	}
}
