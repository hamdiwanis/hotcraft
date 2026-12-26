package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const later = "./app &\nwhile [ ! -e go ]; do sleep 0.05; done\n./app &\nwait\nexit 5"

// instances waits until hotcraft edits two instances, and returns their pids.
func (a *app) instances(from int) (first, second string) {
	a.t.Helper()
	return a.watched(from, "watching"), a.watched(from, "app 2: watching")
}

// Both instances that a script starts are patched, and the second one gets what
// was saved before it came.
func TestScriptTwice(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, later)
	first := a.watched(0, "watching")
	a.want(a.of(first), "label", "v1")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.touch("go")
	second := a.watched(0, "app 2: watching")
	if first == second {
		t.Fatalf("pid %s is both", first)
	}
	a.waitLog("label() in app 2")
	a.want(a.of(second), "label", "v2")
	was := map[string]state{first: a.of(first), second: a.of(second)}
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label() in app, app 2")
	for pid, st := range was {
		now := a.of(pid)
		a.want(now, "label", "v3")
		if now.num("calls") != now.num("tick") || now.num("tick") <= st.num("tick") {
			t.Errorf("%s lost its state: %v, then %v", pid, st, now)
		}
	}
	from := len(a.snapshot(&a.log))
	if said := a.edit("main.cpp", `"v3"`, "nothing"); strings.Count(said, "compile error") != 1 {
		t.Errorf("want one error: %s", said)
	}
	a.edit("main.cpp", "nothing", `"v4"`)
	a.waitLogFrom(from, "label() in app, app 2")

	// One of them ends, and the other one goes on.
	syscall.Kill(was[second].num("pid"), syscall.SIGTERM)
	a.waitLog("app 2: the program ended")
	a.patched(a.edit("main.cpp", `"v4"`, `"v5"`), "label() in app")
	a.want(a.of(first), "label", "v5")
	syscall.Kill(was[first].num("pid"), syscall.SIGTERM)
	a.ends(5)
}

// The first one can end too.
func TestScriptTwiceFirstEnds(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app &\nsleep 0.5\n./app &\nwait\nexit 5")
	first, second := a.instances(0)
	syscall.Kill(a.of(first).num("pid"), syscall.SIGTERM)
	a.waitLog("app: the program ended")
	a.edit("main.cpp", `"v1"`, `"v2"`)
	a.poll("the patch", func() bool { return a.of(second)["label"] == "v2" })
	pid := a.of(second).num("pid")
	a.cmd.Process.Signal(sigterm)
	a.ends(128 + int(sigterm))
	gone(t, pid)
}

// A change that needs a build starts both again.
func TestScriptTwiceBuild(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-exe", filepath.Join(a.dir, "app"), "-build", "sh '" + a.dir + "/build.sh'"}, a.script("./app &\nsleep 0.2\n./app &\nwait"))
	first, second := a.instances(0)
	one, two := a.of(first).num("pid"), a.of(second).num("pid")
	from := len(a.snapshot(&a.log))
	a.edit("app.h", "int a, b;", "int a, b, c;")
	third := a.watched(from, "restarted")
	fourth := a.watched(from, "app 2: watching")
	gone(t, one)
	gone(t, two)
	if first == third || first == fourth || second == third || second == fourth {
		t.Errorf("%s and %s became %s and %s", first, second, third, fourth)
	}
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Count(said, "building: ") != 1 {
		t.Errorf("want one build: %s", said)
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label() in app, app 2")
	a.want(a.of(third), "label", "v2")
	a.want(a.of(fourth), "label", "v2")
}

// Many instances that end soon cost nothing, and nobody hears of them.
func TestShortInstances(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app &\nwhile [ ! -e go ]; do sleep 0.05; done\nfor i in 1 2 3 4 5 6 7 8 9 10 11 12; do TICKS=1 ./app > /dev/null || touch bad; done\ntouch over\nwait")
	first := a.watched(0, "watching")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	from := len(a.snapshot(&a.log))
	a.touch("go")
	a.poll("all to end", func() bool { return a.has("over") })
	if a.has("bad") {
		t.Error("one of them failed")
	}
	time.Sleep(100 * time.Millisecond)
	if said := a.snapshot(&a.log)[from:]; slices.ContainsFunc(said, func(l string) bool { return !strings.Contains(l, "compil") }) {
		t.Errorf("hotcraft talks about them: %s", strings.Join(said, "\n"))
	}
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.of(first), "label", "v3")
}

// Without -build, a script starts the old program again.
func TestInstancesNeedBuild(t *testing.T) {
	t.Parallel()
	a := startScript(t, nil, "./app &\n./app &\nwait")
	first, second := a.instances(0)
	contains(t, a.edit("app.h", "int a, b;", "int a, b, c;"), "a restart is needed: build the program, then type hcc restart")
	if out, err := a.hccArgs("restart", "-pid", second); err == nil || !strings.Contains(out, "restart the first one: hcc restart -pid "+first) {
		t.Errorf("%v: %s", err, out)
	}
	a.sh("sh", "build.sh")
	from := len(a.snapshot(&a.log))
	if out, err := a.hccArgs("restart", "-pid", first); err != nil {
		t.Errorf("%v: %s", err, out)
	}
	a.watched(from, "● app: restarted")
	a.want(a.next(), "area", "9")
}
