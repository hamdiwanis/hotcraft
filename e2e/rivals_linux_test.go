package e2e

import (
	"os"
	"strings"
	"testing"
)

const usesWho = "static int answer() { return who(); }"

var exported = []string{"-rdynamic"}

func buildRivals(t *testing.T, app []string, two ...string) *app {
	t.Helper()
	pic := []string{"-fPIC"}
	return buildTargets(t, "rivals", nil,
		target{library("first"), []string{"first.cpp"}, pic, nil},
		target{library("one"), []string{"one.cpp"}, pic, nil},
		target{library("two"), []string{"two.cpp"}, pic, two},
		target{"app", []string{"main.cpp"}, nil, append(app, "-lfirst")})
}

func (a *app) startRivals(mode string, flags ...string) {
	a.t.Helper()
	a.start(os.Getenv("HOTCRAFT_FAST"), flags, a.dir, library("one"), library("two"), mode)
}

func (a *app) refuses(said, why string) {
	a.t.Helper()
	if !strings.Contains(said, why) || strings.Contains(said, "✓") {
		a.t.Errorf("want %q, got %s", why, said)
	}
}

// The loader takes the program's function also for the library's calls.
func TestSameNameAtStart(t *testing.T) {
	t.Parallel()
	a := buildRivals(t, nil)
	a.startRivals("local")
	first := a.next()
	const why = "who() is in main.cpp now, and libfirst.so has one too, which the loader may take"
	if said := a.edit("first.cpp", "int first()", "int who() { return 7; }\nint first()"); strings.Contains(said, "not patched") {
		t.Errorf("only one has it: %s", said)
	}
	a.refuses(a.edit("main.cpp", "static int answer() { return 1; }", "int who() { return 3; }\n"+usesWho), why)
	a.want(a.next(), "main", "1", "first", "1", "pid", first["pid"])
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "who() is in") {
		t.Errorf("hcc restart: %v %s", err, out)
	}
	a.want(a.next(), "pid", first["pid"])
	a.patched(a.edit("main.cpp", "int who() { return 3; }", "static int who() { return 3; }"), "answer()", "*")
	a.restart()
	a.want(a.next(), "main", "3")
}

func TestSameNameInOneSave(t *testing.T) {
	t.Parallel()
	a := buildRivals(t, nil)
	a.startRivals("local")
	a.next()
	a.says("pause", "paused")
	a.change("first.cpp", "int first() { return 1; }", "int who() { return 7; }\nint first() { return who(); }")
	a.change("main.cpp", "static int answer()", "int who() { return 3; }\nstatic int answer()")
	a.waits("first.cpp", "main.cpp")
	if out, _ := a.hcc("patch"); !strings.Contains(out, "which the loader may take") || strings.Contains(out, "patched first") {
		t.Errorf("hcc patch: %s", out)
	}
	a.want(a.next(), "first", "1")
}

func TestSameNameInPlugins(t *testing.T) {
	t.Parallel()
	one, two := []string{"count + 1", "who() + 1", `extern "C"`, "int who() { return 50; }\n\nextern \"C\""}, []string{"return 1", "return who()", `extern "C"`, "int who() { return 70; }\n\nextern \"C\""}
	for _, c := range []struct {
		mode    string
		options []string
		shared  bool
	}{{"local", nil, false}, {"global", nil, true}, {"needed", []string{"-L.", "-Wl,--no-as-needed", "-lone"}, true}} {
		t.Run(c.mode, func(t *testing.T) {
			t.Parallel()
			a := buildRivals(t, exported, c.options...)
			a.touch("load")
			a.startRivals(c.mode)
			a.next()
			a.patched(a.edit("one.cpp", one...), "get_one")
			a.want(a.next(), "one", "51")
			said := a.edit("two.cpp", two...)
			if c.shared {
				a.refuses(said, "who() is in two.cpp now, and libone.so has one too, which the loader may take")
				a.want(a.next(), "one", "51", "two", "1")
				if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "who() is in two.cpp now") {
					t.Errorf("hcc restart: %v %s", err, out)
				}
				a.edit("two.cpp", "return who()", "return own()", "int who()", "int own()")
				a.want(a.next(), "one", "51", "two", "70")
				a.restart()
				a.poll("the plugins", func() bool { now := a.next(); return now["one"] == "51" && now["two"] == "70" })
				return
			}
			a.patched(said, "get_two")
			a.want(a.next(), "one", "51", "two", "70")
		})
	}
}

// A plugin that is loaded later would have used the program's new function.
func TestSameNameInLaterPlugin(t *testing.T) {
	t.Parallel()
	const who = "int who() { return 70; }\n\nextern \"C\""
	for _, built := range []bool{true, false} {
		t.Run(map[bool]string{true: "built", false: "edited"}[built], func(t *testing.T) {
			t.Parallel()
			a := buildRivals(t, exported)
			edit := []string{"return 1", "return who()", `extern "C"`, who}
			why := "who() is in two.cpp now, and app has one too"
			if built {
				a.rewrite("two.cpp", edit[0], edit[1])
				a.rewrite("two.cpp", edit[2], edit[3])
				a.sh("sh", "build.sh")
				why = "who() is in main.cpp now, and libtwo.so has one too"
			}
			a.startRivals("local")
			a.next()
			a.patched(a.edit("main.cpp", "static int answer() { return 1; }", "int who() { return 3; }\n"+usesWho), "answer()", "*")
			if !built {
				a.edit("two.cpp", edit...)
			}
			from := len(a.snapshot(&a.log))
			a.touch("load")
			a.waitLogFrom(from, why)
		})
	}
}

func TestPluginInitialValue(t *testing.T) {
	t.Parallel()
	a := buildRivals(t, exported)
	a.startRivals("local")
	a.next()
	if said := a.edit("one.cpp", "count = 10", "count = 20", "count + 1", "count + 2"); !strings.Contains(said, "not in the running program now: one.cpp") || !strings.Contains(said, "the new initial value of count needs a build") {
		t.Errorf("the plugin isn't loaded: %s", said)
	}
	a.touch("load")
	a.waitLog("kept the current value of count; the new initial value applies after a build and a restart")
	a.poll("the plugin", func() bool { return a.next()["one"] == "12" })
	pid := a.next()["pid"]
	if out, err := a.hcc("restart"); err == nil || !strings.Contains(out, "libone.so has the old initial value of count") {
		t.Errorf("hcc restart: %v %s", err, out)
	}
	a.want(a.next(), "pid", pid)
	a.sh("sh", "build.sh")
	a.restart()
	a.poll("the plugin", func() bool { return a.next()["one"] == "22" })
}

func TestPluginInitialValueBuild(t *testing.T) {
	t.Parallel()
	a := buildRivals(t, exported)
	a.touch("load")
	a.startRivals("local", "-build", "sh '"+a.dir+"/build.sh'")
	a.next()
	if said := a.edit("one.cpp", "count = 10", "count = 20"); !strings.Contains(said, "kept the current value of count; the new initial value applies after a restart") {
		t.Errorf("a new initial value: %s", said)
	}
	a.want(a.next(), "one", "11")
	a.restart()
	a.poll("the plugin", func() bool { return a.next()["one"] == "21" })
}
