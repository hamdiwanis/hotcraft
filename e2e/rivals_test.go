package e2e

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

const usesWho = "static int answer() { return who(); }"

var exported = []string{"-rdynamic"}

// needsOne links with libone though nothing there is used.
func needsOne() []string {
	if runtime.GOOS == "darwin" {
		return []string{"-L.", "-lone"}
	}
	return []string{"-L.", "-Wl,--no-as-needed", "-lone"}
}

func buildRivals(t *testing.T, app []string, two ...string) *app {
	t.Helper()
	return buildRivalsWith(t, nil, app, two...)
}

func buildRivalsWith(t *testing.T, options, app []string, two ...string) *app {
	t.Helper()
	pic := []string{"-fPIC"}
	return buildTargets(t, "rivals", options,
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

// ownNames says that the loader looks for a name only in the library that the
// linker found it in, so libraries that have the same one each keep their own.
const ownNames = runtime.GOOS == "darwin"

// The loader takes the program's function also for the library's calls.
func TestSameNameAtStart(t *testing.T) {
	t.Parallel()
	a := buildRivals(t, nil)
	a.startRivals("local")
	first := a.next()
	if ownNames {
		a.patched(a.edit("first.cpp", "int first() { return 1; }", "int who() { return 7; }\nint first() { return who(); }"), "first()", "*")
		a.patched(a.edit("main.cpp", "static int answer() { return 1; }", "int who() { return 3; }\n"+usesWho), "answer()", "*")
		a.want(a.next(), "main", "3", "first", "7", "pid", first["pid"])
		a.patched(a.edit("main.cpp", "int who() { return 3; }", "static int who() { return 3; }"), "answer()", "*")
		a.restart()
		a.want(a.next(), "main", "3", "first", "7")
		return
	}
	const why = "who() is in main.cpp now, and libfirst.so has one too, which the loader may take"
	if said := a.edit("first.cpp", "int first()", "int who() { return 7; }\nint first()"); strings.Contains(said, "not patched") {
		t.Errorf("only one has it: %s", said)
	}
	a.refuses(a.edit("main.cpp", "static int answer() { return 1; }", "int who() { return 3; }\n"+usesWho), why)
	a.want(a.next(), "main", "1", "first", "1", "pid", first["pid"])
	a.notRestarted("who() is in")
	a.want(a.next(), "pid", first["pid"])
	a.patched(a.edit("main.cpp", "int who() { return 3; }", "static int who() { return 3; }"), "answer()", "*")
	a.restart()
	a.want(a.next(), "main", "3")
}

// A class of the same name in the program and in a library, with other code: the
// loader takes one for both, unless the library keeps to its own.
func TestSameClass(t *testing.T) {
	t.Parallel()
	const timer = "struct Timer { int get() { return 1; } };\n"
	hidden := strings.Replace(timer, "struct", "struct __attribute__((visibility(\"hidden\")))", 1)
	for _, c := range []struct {
		name  string
		with  []string // for the linker of the library
		timer string   // the library's
		one   bool
	}{
		{"linked", nil, timer, true},
		{"-Bsymbolic", []string{"-Wl,-Bsymbolic"}, timer, false},
		{"-Bsymbolic-functions", []string{"-Wl,-Bsymbolic-functions"}, timer, false},
		{"hidden", nil, hidden, false},
	} {
		if c.with != nil && runtime.GOOS == "darwin" {
			continue // only ELF has them
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := buildTargets(t, "rivals", nil,
				target{library("first"), []string{"first.cpp"}, []string{"-fPIC"}, c.with},
				target{"app", []string{"main.cpp"}, nil, []string{"-lfirst"}})
			a.rewrite("first.cpp", "int first() { return 1; }", "int own() { return 1; }\nint first() { return own(); }")
			a.sh("sh", "build.sh")
			a.startRivals("local")
			a.next()
			a.patched(a.edit("main.cpp", "static int answer() { return 1; }", timer+"static int answer() { return Timer().get(); }"), "answer()", "*")
			said := a.edit("first.cpp", "int first() { return own(); }", strings.Replace(c.timer, "1", "2", 1)+"int first() { return Timer().get(); }")
			a.sh("sh", "build.sh")
			cmd := exec.Command("./app", a.dir, library("one"), library("two"), "local")
			cmd.Dir = a.dir
			out, err := cmd.StdoutPipe()
			if err := errors.Join(err, cmd.Start()); err != nil {
				t.Fatal(err)
			}
			line, err := bufio.NewReader(out).ReadString('\n')
			cmd.Process.Kill()
			cmd.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if c.one {
				a.want(parse(line), "main", "1", "first", "1")
				a.refuses(said, "first.cpp and main.cpp each have a function Timer::get(), and a new build would use only one of them, also in "+library("first")+". Give one of them another name")
				return
			}
			a.want(parse(line), "main", "1", "first", "2")
			a.patched(said, "first()", "*")
			a.want(a.next(), "main", "1", "first", "2")
		})
	}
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
	if ownNames {
		if out, err := a.hcc("patch"); err != nil || !strings.Contains(out, "patched first") {
			t.Errorf("hcc patch: %s", out)
		}
		a.want(a.next(), "first", "7")
		return
	}
	if out, _ := a.hcc("patch"); !strings.Contains(out, "which the loader may take") || strings.Contains(out, "patched first") {
		t.Errorf("hcc patch: %s", out)
	}
	a.want(a.next(), "first", "1")
}

func TestSameNameInPlugins(t *testing.T) {
	t.Parallel()
	same := []string{"-DGET=get"}
	one, two := []string{"count + 1", "who() + 1", "static int value()", "int who() { return 50; }\n\nstatic int value()"}, []string{"return 1", "return who()", "static int value()", "int who() { return 70; }\n\nstatic int value()"}
	for _, c := range []struct {
		name, mode string
		defines    []string
		options    []string
		shared     bool
	}{
		{"local", "local", nil, nil, false},
		{"global", "global", nil, nil, true},
		{"needed", "local", nil, needsOne(), true},
		{"later global", "later", nil, nil, true},
		{"same names", "local", same, nil, false},
		{"same names, global", "global", same, nil, true},
		{"same names, later global", "later", same, nil, true},
		{"same names, needed", "local", same, needsOne(), true},
		{"the program has them too", "global", append(same, "-DALSO"), nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := buildRivalsWith(t, c.defines, exported, c.options...)
			a.touch("load")
			a.startRivals(c.mode)
			a.next()
			a.patched(a.edit("one.cpp", one...), "value()")
			a.want(a.next(), "one", "51")
			if c.mode == "later" {
				a.share()
			}
			said := a.edit("two.cpp", two...)
			if c.shared && !ownNames {
				a.refuses(said, "who() is in two.cpp now, and libone.so has one too, which the loader may take")
				a.want(a.next(), "one", "51", "two", "1")
				a.notRestarted("who() is in two.cpp now")
				a.edit("two.cpp", "return who()", "return own()", "int who()", "int own()")
				a.want(a.next(), "one", "51", "two", "70")
				a.restart()
				a.poll("the plugins", func() bool { now := a.next(); return now["one"] == "51" && now["two"] == "70" })
				return
			}
			a.patched(said, "value()")
			a.want(a.next(), "one", "51", "two", "70")
			a.restart()
			a.poll("the plugins", func() bool { now := a.next(); return now["one"] == "51" && now["two"] == "70" })
		})
	}
}

// share makes a plugin RTLD_GLOBAL that is loaded already.
func (a *app) share() {
	a.t.Helper()
	a.touch("share")
	a.poll("the plugin to be shared", func() bool { return a.next()["shared"] == "1" })
}

// A plugin that is made global after another one was loaded isn't used by what
// that one had by then, so hcc can't tell whether the two share a class. On
// macOS it never can.
func TestSameClassInPlugins(t *testing.T) {
	t.Parallel()
	for mode, shared := range map[string]bool{"local": false, "later": true} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			a := buildRivals(t, exported)
			a.touch("load")
			a.startRivals(mode)
			a.next()
			class := "struct Same { virtual int is() { return 40; } };\nstatic int value()"
			a.patched(a.edit("one.cpp", "static int value()", class, "return count + 1", "Same *volatile s = new Same; return s->is() + 1"), "value()", "*")
			a.want(a.next(), "one", "41")
			if shared {
				a.share()
			}
			said := a.edit("two.cpp", "static int value()", class, "return 1", "Same *volatile s = new Same; return s->is() + 2")
			if shared || ownNames {
				a.refuses(said, "can't tell")
				a.want(a.next(), "two", "1")
				return
			}
			a.patched(said, "value()", "*")
			a.want(a.next(), "two", "42")
		})
	}
}

// A plugin that is loaded later would have used the program's new function.
func TestSameNameInLaterPlugin(t *testing.T) {
	t.Parallel()
	const who = "int who() { return 70; }\n\nstatic int value()"
	for _, built := range []bool{true, false} {
		t.Run(map[bool]string{true: "built", false: "edited"}[built], func(t *testing.T) {
			t.Parallel()
			a := buildRivals(t, exported)
			edit := []string{"return 1", "return who()", "static int value()", who}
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
			if ownNames {
				a.poll("the plugin", func() bool { return a.next()["two"] == "70" })
				a.want(a.next(), "main", "3")
				return
			}
			a.waitLogFrom(from, why)
		})
	}
}

// eachValue runs a test with an ordinary variable and with a thread-local one.
// eachValue runs a test with a variable that keeps its value, and with one that gets the new
// one, as the plugin only reads it.
func eachValue(t *testing.T, test func(t *testing.T, a *app, live bool)) {
	t.Parallel()
	for name, options := range map[string][]string{"static": {"-DRESET"}, "thread-local": {"-DEACH=thread_local"}, "only read": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, buildRivalsWith(t, options, exported), options == nil)
		})
	}
}

func TestPluginInitialValue(t *testing.T) { eachValue(t, keepsValue) }

func keepsValue(t *testing.T, a *app, live bool) {
	says, one := "kept the current value of count; the new initial value applies after a build and a restart", "12"
	if live {
		says, one = "count has its new initial value now, in "+library("one")+", loaded just now", "22"
	}
	a.startRivals("local")
	a.next()
	if said := a.edit("one.cpp", "count = 10", "count = 20", "count + 1", "count + 2"); !strings.Contains(said, "not in the running program now: one.cpp") || !strings.Contains(said, "the new initial value of count needs a build") {
		t.Errorf("the plugin isn't loaded: %s", said)
	}
	a.touch("load")
	a.waitLog(says)
	a.poll("the plugin", func() bool { return a.next()["one"] == one })
	pid := a.next()["pid"]
	a.notRestarted(library("one") + " has the old initial value of count")
	a.want(a.next(), "pid", pid)
	a.sh("sh", "build.sh")
	a.restart()
	a.poll("the plugin", func() bool { return a.next()["one"] == "22" })
}

func TestPluginInitialValueBuild(t *testing.T) { eachValue(t, buildsValue) }

func buildsValue(t *testing.T, a *app, live bool) {
	says, one := "kept the current value of count; the new initial value applies after a restart", "11"
	if live {
		says, one = "count has its new initial value now", "21"
	}
	a.touch("load")
	a.startRivals("local", "-build", "sh '"+a.dir+"/build.sh'")
	a.next()
	if said := a.edit("one.cpp", "count = 10", "count = 20"); !strings.Contains(said, says) {
		t.Errorf("a new initial value: %s", said)
	}
	a.want(a.next(), "one", one)
	pid := a.next()["pid"]
	a.restart()
	a.poll("the plugin", func() bool { now := a.next(); return now["one"] == "21" && now["pid"] != pid })
}
