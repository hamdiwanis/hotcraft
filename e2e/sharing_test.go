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

	loaded("loner", "41")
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

	said := a.edit("main.cpp", "int own() { return 1; }", "int own() { return 2; }")
	a.patched(said, "own()")
	a.also(said, "also in 2 processes")
	said = a.edit("shared.h", "STEP 1", "STEP 2")
	a.patched(said, "power()")
	a.also(said, "also in the process", "it loaded "+library("plugin")+" itself, which was built with another shared.h", first["loner"]["pid"])
	a.want(a.from("main"), "power", "2")
	a.want(a.from("early"), "power", "2")
	a.want(a.from("loner"), "own", "2", "power", "1", "plugin", "41")

	// This one loads it when the change was already made.
	loads("early", "41")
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
	said = a.edit("plugin.cpp", "int size;", "int size, more;", "part.size + 3", "part.size + 4")
	if !strings.Contains(said, "client: not patched") || !strings.Contains(said, "server: the old code stays until client has the change too") {
		t.Errorf("want a refusal: %s", said)
	}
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
