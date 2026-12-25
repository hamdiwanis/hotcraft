package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func buildSharing(t *testing.T, programs ...string) *app {
	t.Helper()
	targets := []target{
		{library("engine"), []string{"engine.cpp"}, []string{"-fPIC"}, nil},
		{library("plugin"), []string{"plugin.cpp"}, []string{"-fPIC"}, nil},
	}
	for _, p := range programs {
		targets = append(targets, target{p, []string{"main.cpp"}, nil, []string{"-lengine"}})
	}
	return buildTargets(t, "sharing", nil, targets...)
}

// also checks what a patch said about the processes that the program forked.
func (a *app) also(said, forks string, not ...string) {
	a.t.Helper()
	if strings.Contains(said, "it forked") != (forks != "") || !strings.Contains(said, forks) {
		a.t.Errorf("want %q: %s", forks, said)
	}
	if strings.Contains(said, "old code") != (len(not) > 0) {
		a.t.Errorf("want old code in %v: %s", not, said)
	}
	for _, s := range not {
		if !strings.Contains(said, s) {
			a.t.Errorf("want %q: %s", s, said)
		}
	}
}

// lonerOld waits until hotcraft says that a fork loaded an old plugin.
func (a *app) lonerOld(from int, pid string) {
	a.t.Helper()
	a.waitLogFrom(from, "pid "+pid+", which the program forked, runs old code: it loaded "+library("plugin")+" itself, which was built with another plugin.cpp")
}

// Forks have the program's libraries from before the fork, and may load others.
func TestForksLibraries(t *testing.T) {
	t.Parallel()
	a := buildSharing(t, "app")
	a.killForks()
	a.touch("forks")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"), a.dir, "main")
	a.waitLog("watching")
	first := map[string]state{}
	for _, n := range []string{"main", "early", "loner"} {
		first[n] = a.from(n)
		a.want(first[n], "own", "1", "power", "1", "plugin", "0")
	}
	loaded := func(name, value string) {
		t.Helper()
		a.touch(name + ".load")
		a.poll("the plugin of "+name, func() bool { return a.from(name)["plugin"] == value })
	}

	said := a.edit("engine.cpp", "return 1;", "return 2;")
	a.patched(said, "power()")
	a.also(said, "also in 2 processes")
	for n := range first {
		a.want(a.from(n), "power", "2")
	}

	// The plugin comes after two of the forks and before the third.
	loaded("main", "41")
	syscall.Kill(first["main"].num("pid"), syscall.SIGUSR1)
	first["late"] = a.from("late")
	a.want(first["late"], "power", "2", "plugin", "41")
	said = a.edit("plugin.cpp", "part.size + 1", "part.size + 2")
	a.patched(said, "plugin_value")
	a.also(said, "also in the process")
	a.want(a.from("main"), "plugin", "42")
	a.want(a.from("late"), "plugin", "42")
	a.want(a.from("early"), "plugin", "0")
	said = a.edit("main.cpp", "int own() { return 1; }", "int own() { return 2; }")
	a.patched(said, "own()")
	a.also(said, "also in 3 processes")
	for n := range first {
		a.want(a.from(n), "own", "2")
	}

	from := len(a.snapshot(&a.log))
	loaded("loner", "41")
	a.lonerOld(from, first["loner"]["pid"])
	said = a.edit("plugin.cpp", "part.size + 2", "part.size + 3")
	a.patched(said, "plugin_value")
	a.also(said, "also in the process", "it has a "+library("plugin")+" of its own", first["loner"]["pid"])
	a.want(a.from("main"), "plugin", "43")
	a.want(a.from("late"), "plugin", "43")
	a.want(a.from("loner"), "plugin", "41", "own", "2")

	// New code that only works where the plugin is.
	said = a.edit("main.cpp", "int own() { return 2; }", "int own() { return 100 + plugin_value(); }")
	a.patched(said, "own()")
	a.also(said, "also in the process", "it lacks "+library("plugin")+", which the new code uses", first["early"]["pid"])
	a.want(a.from("main"), "own", "143")
	a.want(a.from("late"), "own", "143")
	a.want(a.from("early"), "own", "2", "power", "2")

	a.edit("main.cpp", "100 + plugin_value()", "3")
	a.touch("late.close")
	a.poll("the plugin of late to go", func() bool { return a.from("late")["plugin"] == "0" })
	said = a.edit("plugin.cpp", "part.size + 3", "part.size + 4")
	a.patched(said, "plugin_value")
	a.want(a.from("main"), "plugin", "44", "own", "3")
	a.want(a.from("late"), "plugin", "0", "own", "3")
	if said := a.edit("engine.cpp", "return 2;", "return 3;"); !strings.Contains(said, "also in the process it forked") {
		t.Errorf("want the latest fork: %s", said)
	}
	a.want(a.from("late"), "power", "3")
	for n, was := range first {
		if st := a.from(n); st["pid"] != was["pid"] || st.num("n") <= was.num("n") {
			t.Errorf("%s lost its state: %v, then %v", n, was, st)
		}
	}
}

// A fork that loaded a library itself can't get new code for a header that the
// library was built with, too.
func TestForksOwnLibrary(t *testing.T) {
	t.Parallel()
	a := buildSharing(t, "app")
	a.killForks()
	a.touch("forks")
	a.rewrite("shared.h", "int power();", "int power();\n#define STEP 1")
	a.rewrite("engine.cpp", "return 1;", "return STEP;")
	a.rewrite("plugin.cpp", "part.size + 1", "part.size + STEP")
	a.put("own.h", "#include \"shared.h\"\n")
	a.rewrite("plugin.cpp", `"shared.h"`, `"own.h"`) // nothing else uses that
	a.sh("sh", "build.sh")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"), a.dir, "main")
	a.waitLog("watching")
	first := map[string]state{}
	for _, n := range []string{"main", "early", "loner"} {
		first[n] = a.from(n)
	}
	loads := func(name, value string) {
		t.Helper()
		a.touch(name + ".load")
		a.poll("the plugin of "+name, func() bool { return a.from(name)["plugin"] == value })
	}
	loads("loner", "41")

	// The program itself doesn't have the plugin yet.
	from := len(a.snapshot(&a.log))
	said := a.edit("plugin.cpp", "part.size + STEP", "part.size + STEP + 4")
	if strings.Contains(said, "patched") {
		t.Errorf("nothing was: %s", said)
	}
	a.lonerOld(from, first["loner"]["pid"])
	a.edit("plugin.cpp", "part.size + STEP + 4", "part.size + STEP")

	said = a.edit("main.cpp", "int own() { return 1; }", "int own() { return 2; }")
	a.patched(said, "own()")
	a.also(said, "also in 2 processes")
	said = a.edit("shared.h", "STEP 1", "STEP 2")
	a.patched(said, "power()")
	a.also(said, "also in the process", "it loaded "+library("plugin")+" itself, which was built with another shared.h", first["loner"]["pid"])
	a.want(a.from("main"), "power", "2")
	a.want(a.from("early"), "power", "2")
	a.want(a.from("loner"), "own", "2", "power", "1", "plugin", "41")

	// This one loads it when the change was already made, and is told apart at once.
	from = len(a.snapshot(&a.log))
	loads("early", "41")
	a.waitLogFrom(from, "pid "+first["early"]["pid"]+", which the program forked, runs new code with an old library: it loaded "+library("plugin")+" itself, which was built with another shared.h")
	a.waitLogFrom(from, "build it, and start the program again")
	said = a.edit("main.cpp", "int own() { return 2; }", "int own() { return 3; }")
	a.patched(said, "own()")
	a.also(said, "", "it loaded "+library("plugin")+" itself", first["early"]["pid"], first["loner"]["pid"])
	a.want(a.from("main"), "own", "3")
	a.want(a.from("early"), "own", "2")
	loads("main", "42")
	for n, was := range first {
		if st := a.from(n); st["pid"] != was["pid"] || st.num("n") <= was.num("n") {
			t.Errorf("%s lost its state: %v, then %v", n, was, st)
		}
	}
}

// With -build, a fork with new code and an old library doesn't last.
func TestForksOwnLibraryBuild(t *testing.T) {
	t.Parallel()
	a := buildSharing(t, "app")
	a.killForks()
	a.touch("forks")
	a.rewrite("shared.h", "int power();", "int power();\n#define STEP 1")
	a.rewrite("engine.cpp", "return 1;", "return STEP;")
	a.rewrite("plugin.cpp", "part.size + 1", "part.size + STEP")
	a.sh("sh", "build.sh")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}, filepath.Join(a.dir, "app"), a.dir, "main")
	a.waitLog("watching")
	a.patched(a.edit("shared.h", "STEP 1", "STEP 2"), "power()")
	from := len(a.snapshot(&a.log))
	a.says("restart", "restarted")
	a.waitLogFrom(from, "● restarted")
	first := a.from("early")
	a.want(first, "power", "2")

	from = len(a.snapshot(&a.log))
	a.touch("early.load")
	a.waitLogFrom(from, "a restart is needed")
	a.waitLogFrom(from, "● restarted")
	a.poll("another fork with the new plugin", func() bool {
		st := a.from("early")
		return st["pid"] != first["pid"] && st["power"] == "2" && st["plugin"] == "42"
	})
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Count(said, "a restart is needed") != 1 {
		t.Errorf("want one restart: %s", said)
	}
	time.Sleep(200 * time.Millisecond)
	a.want(a.from("main"), "power", "2")
}

// Two programs have a library in common, and one of them loads another one.
func TestPairLibraries(t *testing.T) {
	t.Parallel()
	a := buildSharing(t, "server", "client")
	exe := func(name string) string { return filepath.Join(a.dir, name) }
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-and", "'" + exe("client") + "' '" + a.dir + "' client"}, exe("server"), a.dir, "server")
	a.waitLog("client: watching")
	loaded := func(name, value string) {
		t.Helper()
		a.touch(name + ".load")
		a.poll("the plugin of "+name, func() bool { return a.from(name)["plugin"] == value })
	}

	a.patched(a.edit("engine.cpp", "return 1;", "return 2;"), "power() in server, client")
	a.want(a.from("server"), "power", "2")
	a.want(a.from("client"), "power", "2")

	said := a.edit("plugin.cpp", "part.size + 1", "part.size + 2")
	for _, n := range []string{"server", "client"} {
		if !strings.Contains(said, n+": not in the running program now: plugin.cpp") {
			t.Errorf("want a word about %s: %s", n, said)
		}
	}
	loaded("client", "42")
	a.waitLog("client: patched plugin_value · ")
	said = a.edit("plugin.cpp", "part.size + 2", "part.size + 3")
	if a.patched(said, "plugin_value in client"); strings.Contains(said, "not in the running program") {
		t.Errorf("the other program doesn't matter: %s", said)
	}
	a.want(a.from("client"), "plugin", "43")

	// The client can't take a change, so the server doesn't get it either when
	// it loads the plugin.
	a.refusedBy("client: not patched", "plugin.cpp", "int size;", "int size, more;", "part.size + 3", "part.size + 4")
	loaded("server", "43")
	a.waitLog("server: " + library("plugin") + " was loaded without the changes that didn't get into the program")
	time.Sleep(100 * time.Millisecond)
	a.want(a.from("server"), "plugin", "43")
	a.want(a.from("client"), "plugin", "43")
	a.patched(a.edit("plugin.cpp", "int size, more;", "int size;"), "plugin_value in server, client")
	a.want(a.from("server"), "plugin", "44")
	a.want(a.from("client"), "plugin", "44")
	a.patched(a.edit("engine.cpp", "return 2;", "return 3;"), "power() in server, client")
}

// The build is shared, and so are the libraries that it makes.
func TestPairLibrariesBuild(t *testing.T) {
	t.Parallel()
	a := buildSharing(t, "server", "client")
	exe := func(name string) string { return filepath.Join(a.dir, name) }
	a.touch("client.load")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'", "-and", "'" + exe("client") + "' '" + a.dir + "' client"}, exe("server"), a.dir, "server")
	a.waitLog("client: watching")
	a.poll("the plugin", func() bool { return a.from("client")["plugin"] == "41" })
	server, client := a.from("server"), a.from("client")

	from := len(a.snapshot(&a.log))
	a.edit("plugin.cpp", "int size;", "int size, more;", "part.size + 1", "part.size + 2")
	a.waitLogFrom(from, "client: restarted")
	a.poll("the new plugin", func() bool { return a.from("client")["plugin"] == "42" })
	if st := a.from("client"); st["pid"] == client["pid"] {
		t.Errorf("the client didn't start again: %v", st)
	}
	a.went(server, a.from("server"))
	a.touch("server.load")
	a.poll("the server's plugin", func() bool { return a.from("server")["plugin"] == "42" })
	a.patched(a.edit("plugin.cpp", "part.size + 2", "part.size + 3"), "plugin_value in server, client")
	a.want(a.from("server"), "plugin", "43")
	a.want(a.from("client"), "plugin", "43")
	a.patched(a.edit("engine.cpp", "return 1;", "return 2;"), "power() in server, client")
	a.went(server, a.from("server"))
}

// The server loads a library that was built from a save while it still keeps
// that save out for the client.
func TestPairLibraryAhead(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, build string
		frame       bool
	}{{"soon", "rm late; sleep 1", false}, {"too late", "rm late; sleep 8", false}, {"never", "echo broken; exit 1", false}, {"frame", "rm late; sleep 1", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := buildSharing(t, "server", "client")
			if c.frame {
				h, err := os.ReadFile("../include/hotcraft.h")
				if err != nil {
					t.Fatal(err)
				}
				a.put("hotcraft.h", string(h))
				a.rewrite("main.cpp", `#include "shared.h"`, "#include \"shared.h\"\n#include \"hotcraft.h\"")
				a.rewrite("main.cpp", "\t\tprint(name, n);", "\t\thotcraft_frame();\n\t\tprint(name, n);")
				a.sh("sh", "build.sh")
			}
			exe := func(name string) string { return filepath.Join(a.dir, name) }
			script, err := os.ReadFile(a.dir + "/build.sh")
			if err != nil {
				t.Fatal(err)
			}
			a.put("build.sh", string(script)+"if [ -e late ]; then touch server.load; "+c.build+"; fi\n")
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.touch("client.load")
			a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'", "-and", "'" + exe("client") + "' '" + a.dir + "' client"}, exe("server"), a.dir, "server")
			a.waitLog("client: watching")
			a.poll("the plugin", func() bool { return a.from("client")["plugin"] == "41" })
			server := a.from("server")

			a.touch("late")
			from := len(a.snapshot(&a.log))
			a.edit("plugin.cpp", "int size;", "int size, more;", "part.size + 1", "part.size + 2")
			if c.frame { // the server can't get this one before dlopen has returned
				a.poll("the load", func() bool { _, err := os.Stat(a.dir + "/server.load"); return err == nil })
				a.rewrite("engine.cpp", "return 1;", "return 2;")
			}
			if c.name != "never" {
				a.waitLogFrom(from, "client: restarted")
			}
			if c.name != "soon" {
				a.waitLogFrom(from, "server: a library was loaded with changes that the program lacks, and a restart is needed")
			}
			if c.name == "never" {
				a.waitLogFrom(from, "client: the build failed (exit status 1); the program goes on with its old code")
				a.waitLogFrom(from, "server: the build failed (exit status 1); the program goes on with a library that may not fit it")
				if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "✓") || !strings.Contains(said, "don't rely on what that does until it has started again") {
					t.Errorf("hotcraft said: %s", said)
				}
				if err := os.Remove(a.dir + "/late"); err != nil {
					t.Fatal(err)
				}
				a.rewrite("plugin.cpp", "part.size + 2", "part.size + 3")
				a.waitLogFrom(from, "client: restarted") // the server's own files don't use the struct
				a.poll("the next save", func() bool { return a.from("server")["plugin"] == "43" && a.from("client")["plugin"] == "43" })
				a.went(server, a.from("server"))
				return
			} else if c.name != "soon" {
				a.waitLogFrom(from, "server: restarted")
			}
			a.poll("the server's plugin", func() bool { return a.from("server")["plugin"] == "42" })
			if st := a.from("server"); c.name == "soon" {
				a.went(server, st)
			} else if st["pid"] == server["pid"] {
				t.Errorf("the server went on with a library that doesn't fit: %v", st)
			}
			if c.frame {
				return // the server's build replaced the client's library
			}
			a.patched(a.edit("plugin.cpp", "part.size + 2", "part.size + 3"), "plugin_value in server, client")
			a.want(a.from("server"), "plugin", "43")
			a.want(a.from("client"), "plugin", "43")
		})
	}
}

// buildStep has a header with a number that the engine and the plugin use.
func buildStep(t *testing.T, programs ...string) *app {
	t.Helper()
	a := buildSharing(t, programs...)
	a.rewrite("shared.h", "int power();", "int power();\n#define STEP 1")
	a.rewrite("engine.cpp", "return 1;", "return STEP;")
	a.rewrite("plugin.cpp", "part.size + 1", "part.size + STEP")
	a.sh("sh", "build.sh")
	return a
}

// A library with a mistake can't get a new header when the program loads it, so
// the program doesn't get that either.
func TestPluginMistake(t *testing.T) {
	const why = "shared.h changed, and plugin.cpp, which uses it, doesn't compile"
	mistake := func(a *app) {
		contains(a.t, a.edit("plugin.cpp", "part.size + STEP", "part.size + STEP +"), "compile error")
	}
	t.Run("one program", func(t *testing.T) {
		t.Parallel()
		a := buildStep(t, "app")
		a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"), a.dir, "main")
		a.waitLog("watching")
		mistake(a)
		contains(t, a.edit("shared.h", "STEP 1", "STEP 2"), "compile error")
		a.refused(a.edit("engine.cpp", "return STEP", "return 10 * STEP"), why)
		a.touch("main.load")
		a.poll("the plugin", func() bool { return a.from("main")["plugin"] == "41" })
		a.want(a.from("main"), "power", "1")
		a.edit("plugin.cpp", "STEP +", "STEP")
		a.poll("the change", func() bool { st := a.from("main"); return st["power"] == "20" && st["plugin"] == "42" })
	})
	t.Run("two programs", func(t *testing.T) {
		t.Parallel()
		a := buildStep(t, "server", "client")
		exe := func(name string) string { return filepath.Join(a.dir, name) }
		a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-and", "'" + exe("client") + "' '" + a.dir + "' client"}, exe("server"), a.dir, "server")
		a.waitLog("client: watching")
		mistake(a)
		contains(t, a.edit("shared.h", "STEP 1", "STEP 2"), "compile error")
		contains(t, a.edit("engine.cpp", "return STEP", "return 10 * STEP"), "compile error") // of the plugin
		for _, n := range []string{"server", "client"} {
			a.touch(n + ".load")
			a.poll("the plugin of the "+n, func() bool { return a.from(n)["plugin"] == "41" })
			a.want(a.from(n), "power", "1", "plugin", "41")
		}
		a.edit("plugin.cpp", "STEP +", "STEP")
		for _, n := range []string{"server", "client"} {
			a.poll(n+" to have the change", func() bool { st := a.from(n); return st["power"] == "20" && st["plugin"] == "42" })
		}
	})
}
