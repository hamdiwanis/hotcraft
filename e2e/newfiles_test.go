package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// since returns what hotcraft said after its first from lines, but not the end
// of a message that began before.
func (a *app) since(from int) string {
	log := a.snapshot(&a.log)[from:]
	for len(log) > 0 && (strings.HasPrefix(log[0], "hcc · waited ") || strings.HasPrefix(log[0], `hcc · hcc restarts the program itself `)) {
		log = log[1:]
	}
	return strings.Join(log, "\n")
}

// hears returns what hotcraft says after do.
func (a *app) hears(do func()) (said string) {
	a.t.Helper()
	from := a.settled()
	do()
	a.poll("hotcraft to say something", func() bool {
		if a.since(from) == "" {
			return false
		}
		time.Sleep(max(pause(), 50*time.Millisecond))
		said = a.since(from)
		return true
	})
	return said
}

// quiet checks that do makes hotcraft say nothing.
func (a *app) quiet(do func()) {
	a.t.Helper()
	from := a.settled()
	do()
	time.Sleep(700 * time.Millisecond)
	if said := a.since(from); said != "" {
		a.t.Errorf("hotcraft said %s", said)
	}
}

func contains(t *testing.T, said string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(said, s) {
			t.Errorf("no %q in: %s", s, said)
		}
	}
}

type command struct {
	Directory string   `json:"directory"`
	File      string   `json:"file"`
	Arguments []string `json:"arguments"`
}

// commands changes compile_commands.json, as cmake does when it runs again.
func (a *app) commands(change func(db []command) []command) {
	a.t.Helper()
	p := filepath.Join(a.dir, "compile_commands.json")
	b, err := os.ReadFile(p)
	if err != nil {
		a.t.Fatal(err)
	}
	var db []command
	if err := json.Unmarshal(b, &db); err != nil {
		a.t.Fatal(err)
	}
	b, _ = json.Marshal(change(db))
	a.save(p, string(b))
}

func (a *app) command(name string, options ...string) command {
	args := append([]string{env("CXX", "c++"), "-std=c++17", "-g", "-O0"}, options...)
	return command{a.dir, filepath.Join(a.dir, name), append(args, "-c", name, "-o", name+".o")}
}

func (a *app) list(name string) {
	a.t.Helper()
	a.commands(func(db []command) []command { return append(db, a.command(name)) })
}

// builds adds a source to the build itself.
func (a *app) builds(name string) {
	a.t.Helper()
	p := filepath.Join(a.dir, "build.sh")
	b, err := os.ReadFile(p)
	if err != nil {
		a.t.Fatal(err)
	}
	s := strings.Replace(string(b), " -o app -pthread ", " -o app -pthread "+name+".o ", 1)
	s = strings.Replace(s, "\n[ ! -e broken ]", "\n"+strings.Join(a.command(name).Arguments, " ")+"\n[ ! -e broken ]", 1)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

const (
	newFile = `#include "new.h"
static int calls = 0;
int from_new_file(int x) { return ++calls * 1000 + add(x); }
int later() { return 1; }
`
	newHeader = "#pragma once\n#include \"app.h\"\ninline int add(int x) { return x + 1; }\nint later();\n"
	oldExtra  = "int extra() { return 0; }"
	newExtra  = "int extra() { return from_new_file(1); }"
)

func (a *app) counts(name string, last int) state {
	a.t.Helper()
	st := a.next()
	if got := st.num(name); got < 1000 || got%1000 != last {
		a.t.Errorf("%s=%d, want ...%03d", name, got, last)
	}
	return st
}

// The build system doesn't know the file yet.
func TestNewFile(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.quiet(func() {
		a.write("new.h", newHeader)
		a.write("new.cpp", newFile)
	})
	said := a.edit("main.cpp", oldExtra, newExtra)
	a.patched(said, "extra()", "*")
	contains(t, said, "new.cpp is new in the program, compiled like ", "compile_commands.json doesn't have it")
	was := a.counts("extra", 2)

	// It is like the others from here on.
	a.patched(a.edit("new.cpp", "add(x)", "add(x) + 1"), "from_new_file(int)")
	now := a.counts("extra", 3)
	if now.num("extra") < was.num("extra") {
		t.Errorf("calls began again: %v, then %v", was, now)
	}
	a.patched(a.edit("new.h", "x + 1", "x + 10"), "add(int)")
	a.counts("extra", 12)
	contains(t, a.edit("new.cpp", "return 1;", "return 2;"), "nothing in the program uses later() yet")
	a.patched(a.edit("main.cpp", newExtra, "int later();\nint extra() { return from_new_file(later()); }"), "extra()", "*")
	a.counts("extra", 13)
	a.patched(a.edit("new.cpp", "return 2;", "return 3;"), "later()")
	a.want(a.counts("extra", 14), "pid", first["pid"])
	contains(t, a.edit("new.cpp", "return 3;", "return 3"), "compile error")
}

func TestNewFileListed(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	said := a.hears(func() { a.list("new.cpp") })
	contains(t, said, "compile_commands.json has new.cpp now. Nothing in the program uses it yet")
	a.quiet(func() { a.commands(func(db []command) []command { return db }) })
	contains(t, a.hears(func() { a.write("new.cpp", newFile+"int more() { return 2; }\n") }), "nothing in the program uses new.cpp yet")
	said = a.edit("main.cpp", oldExtra, newExtra)
	a.patched(said, "extra()", "*")
	contains(t, said, "new.cpp is new in the program")
	if strings.Contains(said, "compiled like") {
		t.Errorf("it has a command of its own: %s", said)
	}
	a.counts("extra", 2)
	a.patched(a.edit("new.cpp", "add(x)", "add(x) + 1"), "from_new_file(int)")
	a.want(a.counts("extra", 3), "pid", first["pid"])
}

// The caller is saved first, then the header, then the source.
func TestNewFileLast(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	contains(t, a.edit("main.cpp", "#include <stdio.h>", "#include \"new.h\"\n#include <stdio.h>", oldExtra, newExtra), "compile error", "new.h")
	said := a.hears(func() { a.write("new.h", newHeader) })
	contains(t, said, "not patched", "the program has no from_new_file(int)")

	// Other files can be patched meanwhile.
	a.patched(a.edit("other.cpp", "scale(shape.side)", "scale(8)"), "other_scaled()")
	a.want(a.next(), "scaled", "8", "extra", "0")

	a.quiet(func() { a.write("another.cpp", "int another() { return 1; }\n") })
	contains(t, a.hears(func() { a.write("new.cpp", strings.Replace(newFile, "calls = 0", "calls = 0,", 1)) }), "new.cpp may have it, but doesn't compile", "new.cpp:2:")
	said = a.hears(func() { a.write("new.cpp", newFile) })
	a.patched(said, "extra()", "*")
	contains(t, said, "new.cpp is new in the program")
	a.want(a.counts("extra", 2), "pid", first["pid"])
}

// The new file is saved while the build runs, which fails without it.
func TestNewFileDuringBuild(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "files")
	first := a.next()
	from := len(a.snapshot(&a.log))
	a.save(filepath.Join(a.dir, "main.cpp"), a.read("main.cpp", oldExtra, newExtra))
	a.waitLogFrom(from, "building")
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.waitLogFrom(from, "the build failed")
	a.waitLogFrom(from, "new.cpp is new in the program")
	a.want(a.counts("extra", 2), "pid", first["pid"])
}

// The program has a weak function, and the new file one to use instead.
func TestNewFileReplacesWeak(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	a.write("new.cpp", "extern \"C\" int more_c() { return 1000; }\n")
	said := a.hears(func() { a.list("new.cpp") })
	contains(t, said, "the program has its own more_c. To use the one in new.cpp, build and start it again")
	if strings.Contains(said, "patched") {
		t.Errorf("it isn't: %s", said)
	}
	a.edit("new.cpp", "extern", "int from_new_file(int x) { return x; }\nextern")
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "more_c", "*")
	st := a.next()
	a.want(st, "extra", "1", "c", itoa(1090+st.num("tick")))
}

// hcc ran knows its functions.
func TestNewFileRan(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	a.write("new.cpp", `#include <unistd.h>
static int pressed(int x) { return x; }
int from_new_file(int x) { return access("`+a.dir+`/press", F_OK) == 0 ? pressed(x) : 0; }
`)
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
	r := a.ran()
	a.touch("press")
	a.poll("the new file's function", func() bool { return a.next()["extra"] == "1" })
	list, said := r.ends("\n")
	if !strings.Contains(list, "new.cpp:2: pressed(int)") {
		t.Errorf("%s\n%s", list, said)
	}
}

func TestNewFileInBuild(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "files")
	first := a.next()
	from := len(a.snapshot(&a.log))
	contains(t, a.edit("main.cpp", oldExtra, newExtra), "a restart is needed", "the program has no from_new_file(int)")
	a.waitLogFrom(from, "the build failed")
	a.write("new.h", newHeader)
	from = len(a.snapshot(&a.log))
	a.write("new.cpp", newFile)
	a.waitLogFrom(from, "✓ patched extra()") // new.h may have started another build that fails
	a.want(a.counts("extra", 2), "pid", first["pid"])

	// A build that has the file, but no command for it.
	a.builds("new.cpp")
	second := a.restarted(first, "app.h", "int side;", "int side, a;")
	if n := second.num("extra"); n%1000 != 2 || n/1000 != second.num("tick") {
		t.Errorf("not a fresh start: %v", second)
	}
	a.patched(a.edit("new.cpp", "add(x)", "add(x) + 1"), "from_new_file(int)")
	a.want(a.counts("extra", 3), "pid", second["pid"])

	// And one with a command.
	a.quiet(func() { a.list("new.cpp") })
	third := a.restarted(second, "app.h", "int side, a;", "int side, a, b;")
	a.patched(a.edit("new.cpp", "add(x) + 1", "add(x) + 2"), "from_new_file(int)")
	a.want(a.counts("extra", 4), "pid", third["pid"])
}

func TestNewFileHook(t *testing.T) {
	t.Parallel()
	a := startFrames(t)
	a.write("third.cpp", "#include \"frames.h\"\n#include \"hotcraft.h\"\nint third() { return 3; }\nHOTCRAFT_AFTER_PATCH(third) { say(\"third:%d;\", third()); }\n")
	said := a.edit("main.cpp", "int first() { return 1;", "int third();\nint first() { return third();")
	a.patched(said, "first()", "*")
	contains(t, said, "third.cpp is new in the program", "added the hook third")
	a.next()
	a.trace(":first(),c_other:1:frame;third:3;")
	a.patched(a.edit("other.cpp", "return 1;", "return 2;"), "second()")
	a.want(a.next(), "first", "3", "second", "2", "torn", "0")
	a.trace("c_other:2:frame;third:3;")
}

// The build has neither the new file nor the new name of the other, so hcc
// can't start the program again until somebody builds it.
func TestNewFileRestart(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
	contains(t, a.hears(func() {
		os.Rename(filepath.Join(a.dir, "other.cpp"), filepath.Join(a.dir, "renamed.cpp"))
	}), "renamed.cpp has functions or variables that were in other.cpp")
	a.patched(a.edit("renamed.cpp", "scale(shape.side)", "scale(8)"), "other_scaled()")

	contains(t, a.notRestarted("new.cpp is new, and the build doesn't have it"), "build the program again", "other.cpp is gone, and the build still has it")
	a.patched(a.edit("new.cpp", "add(x)", "add(x) + 1"), "from_new_file(int)")
	st := a.counts("extra", 3)
	a.want(st, "scaled", "8", "pid", first["pid"])
	if st.num("other") < 500+st.num("tick") {
		t.Errorf("counter began again: %v", st)
	}

	a.builds("new.cpp")
	a.write("build.sh", strings.ReplaceAll(a.read("build.sh"), "other.cpp", "renamed.cpp"))
	a.sh("sh", filepath.Join(a.dir, "build.sh"))
	a.restart()
	now := a.counts("extra", 3)
	if now["pid"] == first["pid"] {
		t.Error("still the old process")
	}
	a.want(now, "scaled", "8")
	a.patched(a.edit("new.cpp", "add(x) + 1", "add(x) + 2"), "from_new_file(int)")
	a.patched(a.edit("renamed.cpp", "scale(8)", "scale(9)"), "other_scaled()")
	a.want(a.counts("extra", 4), "scaled", "9", "pid", now["pid"])
}

func TestNewFileRemoved(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.write("new.h", newHeader)
	a.write("new.cpp", newFile)
	a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
	a.patched(a.edit("main.cpp", newExtra, oldExtra), "extra()")
	os.Remove(filepath.Join(a.dir, "new.cpp"))
	a.restart()
	second := a.next()
	a.want(second, "extra", "0")
	if second["pid"] == first["pid"] {
		t.Error("still the old process")
	}
	a.patched(a.both(map[string]string{"new.cpp": newFile, "main.cpp": a.read("main.cpp", oldExtra, newExtra)}), "extra()", "*")
	a.want(a.counts("extra", 2), "pid", second["pid"])
}

// The function goes on, but no build could link it, so its code can't follow a
// header.
func TestGoneFile(t *testing.T) {
	t.Parallel()
	const uses = "new.cpp is gone, but main.cpp still uses from_new_file(int)"
	start := func(t *testing.T) (*app, state) {
		t.Parallel()
		a := startProgram(t, "files")
		first := a.next()
		a.write("new.h", newHeader)
		a.write("new.cpp", newFile)
		a.patched(a.edit("main.cpp", oldExtra, newExtra), "extra()", "*")
		return a, first
	}
	remove := func(a *app, name string) {
		if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
			a.t.Fatal(err)
		}
	}
	unlist := func(a *app, name string) {
		a.commands(func(db []command) []command {
			return slices.DeleteFunc(db, func(c command) bool { return filepath.Base(c.File) == name })
		})
	}
	extra := func(a *app, want int) {
		a.t.Helper()
		if st := a.next(); st.num("extra")%1000 != want {
			a.t.Errorf("extra=%s, want ...%03d", st["extra"], want)
		}
	}
	t.Run("back", func(t *testing.T) {
		a, first := start(t)
		remove(a, "new.cpp")
		a.refused(a.edit("new.h", "return x + 1;", "return x + 5;"), uses)
		extra(a, 2)
		a.notRestarted(uses)
		a.patched(a.hears(func() { a.write("new.cpp", newFile) }), "add(int)")
		extra(a, 6)
		a.want(a.next(), "pid", first["pid"])
	})
	t.Run("elsewhere", func(t *testing.T) {
		a, first := start(t)
		remove(a, "new.cpp")
		a.refused(a.edit("new.h", "return x + 1;", "return x + 5;"), uses)
		a.patched(a.hears(func() { a.write("other_place.cpp", newFile) }), "add(int)")
		extra(a, 6)
		a.want(a.next(), "pid", first["pid"])
	})
	t.Run("not used any more", func(t *testing.T) {
		a, first := start(t)
		remove(a, "new.cpp")
		a.refused(a.edit("app.h", "x * 1", "x * 3"), uses)
		a.want(a.next(), "scaled", "7")
		a.patched(a.edit("main.cpp", newExtra, oldExtra), "extra()", "*")
		a.want(a.next(), "scaled", "21", "extra", "0")
		a.patched(a.edit("app.h", "x * 3", "x * 2"), "scale(int)")
		a.want(a.next(), "scaled", "14", "pid", first["pid"])
	})
	t.Run("not listed any more", func(t *testing.T) {
		a, _ := start(t)
		a.quiet(func() { a.list("new.cpp") })
		contains(t, a.hears(func() {
			remove(a, "new.cpp")
			unlist(a, "new.cpp")
		}), "compile_commands.json doesn't have new.cpp anymore")
		a.refused(a.edit("new.h", "return x + 1;", "return x + 5;"), uses)
		extra(a, 2)
	})
	t.Run("built", func(t *testing.T) {
		t.Parallel()
		a := startProgram(t, "files")
		a.patched(a.edit("main.cpp", oldExtra, "int extra() { return 5; }"), "extra()")
		contains(t, a.hears(func() {
			remove(a, "other.cpp")
			unlist(a, "other.cpp")
		}), "compile_commands.json doesn't have other.cpp anymore")
		a.refused(a.edit("app.h", "x * 1", "x * 3"), "other.cpp is gone, but main.cpp still uses other_bump(), other_scaled()")
		a.want(a.next(), "scaled", "7", "extra", "5")
		a.notRestarted("other.cpp is gone, and the build still has it")
	})
	t.Run("in a library", func(t *testing.T) {
		t.Parallel()
		a := startLibs(t)
		a.patched(a.edit("engine.cpp", "return counter * 1;", "return counter * 2;"), "engine_tick()")
		remove(a, "engine.cpp")
		a.refused(a.edit("shared.h", "x * 1", "x * 3"), "engine.cpp is gone, and "+library("engine")+" still has its old code")
		a.want(a.next(), "scaled", "7/7")
	})
}

// The function goes on, but no build could link the program, so its code can't
// follow a header.
func TestGoneFunction(t *testing.T) {
	t.Parallel()
	const uses, scaled = "other_scaled() is gone, but main.cpp still uses it", "int other_scaled() { return K; }\n"
	start := func(t *testing.T) (*app, state) {
		t.Parallel()
		a := build(t, "files")
		a.write("k.h", "#define K 10\n")
		replace(t, filepath.Join(a.dir, "main.cpp"), "other_scaled()", "shown()", "int extra()", "int shown() { return other_scaled(); }\nint extra()")
		a.write("other.cpp", "#include \"app.h\"\n#include \"k.h\"\nint other_bump() { return K; }\n"+scaled)
		a.sh("sh", "build.sh")
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		first := a.next()
		a.edit("other.cpp", scaled, "")
		a.refused(a.edit("k.h", "K 10", "K 20"), uses)
		a.want(a.next(), "other", "10", "scaled", "10")
		return a, first
	}
	now := func(a *app, first state, other, scaled string) {
		a.t.Helper()
		a.want(a.next(), "other", other, "scaled", scaled, "pid", first["pid"])
	}
	t.Run("back", func(t *testing.T) {
		a, first := start(t)
		a.patched(a.hears(func() { a.write("other.cpp", a.text("other.cpp")+scaled) }), "other_bump()", "*")
		now(a, first, "20", "20")
	})
	t.Run("elsewhere", func(t *testing.T) {
		a, first := start(t)
		a.patched(a.hears(func() { a.write("place.cpp", "#include \"k.h\"\n"+scaled) }), "other_bump()", "*")
		now(a, first, "20", "20")
	})
	t.Run("not used any more", func(t *testing.T) {
		a, first := start(t)
		a.patched(a.edit("main.cpp", "return other_scaled();", "return 5;"), "shown()", "*")
		now(a, first, "20", "5")
	})
	t.Run("header as before", func(t *testing.T) {
		a, first := start(t)
		contains(t, a.edit("k.h", "K 20", "K 10"), "no function changed")
		a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { return 1; }"), "extra()")
		now(a, first, "10", "10")
	})
}

// The save that removes a function says so if something may still call it.
func TestGoneButRuns(t *testing.T) {
	t.Parallel()
	const head = "#include \"app.h\"\n#include \"k.h\"\n#ifndef D\n#define D 0\n#endif\nint base() { return 10 + K; }\n"
	start := func(t *testing.T, other, more string) *app {
		t.Parallel()
		files := sources(t, "files")
		files["k.h"], files["other.cpp"] = "#define K 100\n", head+other
		files["more.cpp"] = "#include \"k.h\"\n" + more
		a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
		a.start(os.Getenv("HOTCRAFT_FAST"), nil)
		a.next()
		return a
	}
	save := func(a *app, file string, pairs ...string) string {
		a.t.Helper()
		return a.hears(func() { a.change(file, pairs...) })
	}
	silent := func(a *app, said string) {
		a.t.Helper()
		if strings.Contains(said, "may still") {
			a.t.Error(said)
		}
	}
	t.Run("called", func(t *testing.T) {
		const scaled = "int other_scaled() { return 10; }\n"
		a := start(t, "int other_bump() { return base(); }\n"+scaled, "")
		events := a.follow(a.dir)
		note := "other.cpp has no code for other_scaled() any more, but it may still run as it was"
		contains(t, save(a, "other.cpp", scaled, ""), "no function changed", "hcc ! "+note)
		a.poll("the event", func() bool { return events.next("unchanged").Unsure == note })
		silent(a, save(a, "other.cpp", "10 + K", "20 + K"))
		a.patched(a.hears(func() { a.write("other.cpp", a.text("other.cpp")+strings.Replace(scaled, "10", "11", 1)) }), "other_scaled()")
		a.want(a.next(), "other", "120", "scaled", "11")
	})
	t.Run("by a removed one", func(t *testing.T) {
		const scaled, more = "int other_scaled() { return more(); }\n", "int more() { return 5 + K; }\n"
		a := start(t, "int more();\nint other_bump() { return base(); }\n"+scaled, more)
		contains(t, save(a, "other.cpp", scaled, ""), "no code for other_scaled() any more")
		contains(t, save(a, "more.cpp", more, ""), "more.cpp has no code for more() any more")
		a.refused(save(a, "k.h", "K 100", "K 200"), "other_scaled() is gone, but main.cpp still uses it")
		a.want(a.next(), "scaled", "105")
	})
	const holds = "static int (*hold)();\nint other_bump() { return base() + 0 * never(); }\nint other_scaled() { if (!hold) hold = cb; return hold(); }\n"
	t.Run("pointer", func(t *testing.T) {
		const gone = "static int cb() { return D + K; }\nstatic int never() { return D + K; }\n"
		a := start(t, gone+holds, "")
		contains(t, save(a, "other.cpp", gone, "", " + 0 * never()", "", "if (!hold) hold = cb; ", ""), "patched ", "! other.cpp has no code for cb() any more, but it may still run")
		silent(a, save(a, "k.h", "K 100", "K 200"))
		a.want(a.next(), "other", "210", "scaled", "100")
	})
	t.Run("renamed, then another option", func(t *testing.T) {
		a := start(t, "static int cb() { return D + K; }\nstatic int never() { return 0; }\n"+holds, "")
		contains(t, save(a, "other.cpp", "int cb()", "int cb2()", "hold = cb;", "hold = cb2;"), "no code for cb() any more")
		a.hears(func() {
			a.commands(func(db []command) []command {
				for i := range db {
					if filepath.Base(db[i].File) == "other.cpp" {
						db[i].Arguments = slices.Insert(db[i].Arguments, 1, "-DD=1")
					}
				}
				return db
			})
		})
		a.want(a.next(), "scaled", "100")
	})
	t.Run("object", func(t *testing.T) {
		const gone = "namespace {\nstruct X : B { ~X() {} int go() override { return K; } };\n}\nstruct U : B { int go() override { return K; } };\nstatic int used() { U u; return u.go(); }\n"
		// What used() leaves on the stack could still be a call for all that hcc knows.
		const clear = "static void clear() { volatile char over[1000]; for (volatile char &c : over) c = 0; }\n"
		a := start(t, "struct B { virtual ~B() {} virtual int go() = 0; };\n"+gone+clear+"static B *hold;\nint other_bump() { int n = used(); clear(); return n + base(); }\nint other_scaled() { if (!hold) hold = new X; return hold->go(); }\n", "")
		contains(t, save(a, "other.cpp", gone, "", "int n = used();", "int n = 0;", "if (!hold) hold = new X; ", ""), "has no code for (anonymous namespace)::X::go() any more, but it may")
		a.want(a.next(), "other", "110", "scaled", "100")
	})
	t.Run("lambda", func(t *testing.T) {
		const gone = "void fill() { int n = 1; hold = [n] { return K + n; }; }\n"
		a := start(t, "#include <functional>\nstatic std::function<int()> hold;\n"+gone+"int other_bump() { return base(); }\nint other_scaled() { if (!hold) fill(); return hold(); }\n", "")
		contains(t, save(a, "other.cpp", gone, "", "if (!hold) fill(); ", ""), "has no code for fill()::", "::operator()", "any more, but it may")
		a.want(a.next(), "scaled", "101")
	})
	t.Run("file", func(t *testing.T) {
		a := start(t, "int other_bump() { return base(); }\nint other_scaled() { return 1; }\n", "")
		a.patched(a.hears(func() {
			a.write("new.cpp", "#include \"app.h\"\n#include \"k.h\"\nstatic int cb() { return K; }\nint from_new_file(int) { hold = cb; return 0; }\n")
			a.change("app.h", "int step(int x);", "int step(int x);\nextern int (*hold)();")
			a.change("main.cpp", "int extra() { return 0; }", "int (*hold)();\nint extra() { if (!hold) from_new_file(1); return hold(); }")
		}), "extra()", "*")
		a.want(a.next(), "extra", "100")
		silent(a, save(a, "main.cpp", "if (!hold) from_new_file(1); ", ""))
		os.Remove(filepath.Join(a.dir, "new.cpp"))
		a.settled()
		contains(t, save(a, "k.h", "K 100", "K 200"), "patched base()", "! new.cpp has no code for cb() any more, but it may still run")
		a.want(a.next(), "extra", "100")
	})
}

func TestStrayFiles(t *testing.T) {
	t.Parallel()
	a := build(t, "files")
	const one = "int from_new_file(int x) { return x; }\n"
	a.write("before.cpp", one)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	contains(t, a.edit("main.cpp", oldExtra, newExtra), "not patched", "before.cpp has it, but was there before")
	a.want(a.next(), "extra", "0")

	a.quiet(func() { a.write(".#new.cpp", one) })
	contains(t, a.hears(func() { a.write("test.cpp", one+"int main() { return from_new_file(1); }\n") }), "test.cpp defines it, but also main")
	said := a.hears(func() {
		a.write("one.cpp", one)
		a.write("two.cpp", one)
	})
	contains(t, said, futile, "from_new_file(int) is in one.cpp and two.cpp")
	a.want(a.next(), "extra", "0")

	// The other one appears again and doesn't compile.
	os.Remove(filepath.Join(a.dir, "two.cpp"))
	a.write("two.cpp", "from_new_file broken\n")
	said = a.edit("main.cpp", newExtra, newExtra+" // again")
	a.patched(said, "extra()", "*")
	contains(t, said, "one.cpp is new")
	a.want(a.next(), "extra", "1")
}

// A new C file, whose static has the name of another file's.
func TestNewCFile(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	a.write("more.c", "static int counter = 40;\nint more(void) { static int n; return ++n * 1000 + ++counter - n; }\n")
	said := a.edit("main.cpp", oldExtra, "extern \"C\" int more(void);\nint extra() { return more(); }")
	a.patched(said, "extra()", "*")
	contains(t, said, "more.c is new in the program, compiled like util.c")
	was := a.counts("extra", 40)
	a.patched(a.edit("more.c", "++counter - n", "++counter - n + 1"), "more")
	now := a.counts("extra", 41)
	if now.num("extra") < was.num("extra") {
		t.Errorf("n began again: %v, then %v", was, now)
	}
	if now.num("counter") != now.num("tick") || now["pid"] != first["pid"] {
		t.Errorf("another file's counter: %v", now)
	}

	a.write("sub/deep/even.h", "int even(void);\n")
	a.write("sub/deep/even.c", "#include \"even.h\"\nint even(void) { return 8; }\n")
	said = a.edit("main.cpp", "int more(void);", "{\n#include \"sub/deep/even.h\"\n}", "return more();", "return even();")
	contains(t, said, "even.c is new in the program, compiled like ")
	a.want(a.next(), "extra", "8")
}

// A new file with globals, thread-locals and lambdas of its own.
func TestNewFileStartup(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "globals")
	pid := a.next()["pid"]
	const file = `#include "track.h"
#include <functional>
int triple(int n);
static Track made("made", triple(14));
static std::vector<std::function<int(int)>> steps{[](int n) { return n + 1; }, [](int n) { return n * 2; }};
static thread_local int uses = 5;
int from_new_file() {
	int n = made.n;
	for (auto &s : steps) n = s(n);
	return n * 10 + (++uses > 5);
}
`
	a.write("new.cpp", file)
	said := a.edit("main.cpp", "int value() { return 0; }", "int from_new_file();\nint value() { return from_new_file(); }")
	a.patched(said, "value()", "*")
	contains(t, said, "new.cpp is new in the program", "set up the new made, steps")
	a.want(a.next(), "value", "861", "pid", pid)
	a.patched(a.edit("new.cpp", "return n * 2;", "return n * 3;"), "*")
	a.want(a.next(), "value", "1291")
	a.patched(a.edit("new.cpp", "int from_new_file() {", "static Track more(\"more\", 7);\nint from_new_file() {", "return n * 10", "return more.n * 10000 + n * 10"), "from_new_file()", "*")
	a.want(a.next(), "value", "71291")

	// Another one needs what the program is using.
	a.write("counts.cpp", "#include \"track.h\"\nstatic Track counts(\"counts\", counted());\nint from_counts() { return counts.n; }\n")
	a.refused(a.edit("main.cpp", "return from_new_file();", "int from_counts(); return from_counts();"), "the new global counts can't be set up while the program runs: it uses calls, which the program may be using too")
	a.edit("main.cpp", "int from_counts(); return from_counts();", "return from_new_file();")

	// The file gets another name.
	contains(t, a.hears(func() {
		if err := os.Rename(filepath.Join(a.dir, "new.cpp"), filepath.Join(a.dir, "renamed.cpp")); err != nil {
			t.Fatal(err)
		}
	}), "renamed.cpp has functions or variables that were in new.cpp")
	a.patched(a.edit("renamed.cpp", "return n + 1;", "return n + 2;"), "*")
	a.want(a.next(), "value", "71321", "pid", pid)
	if got := a.builtAndDestroyed(); !slices.Equal(got, []string{"built made", "built more"}) {
		t.Errorf("%q", got)
	}
}

// Setting up a new file's global takes too long for one save.
func TestNewFileSlow(t *testing.T) {
	t.Parallel()
	a := startSlow(t)
	pid := a.next()["pid"]
	a.write("new.cpp", "#include \"track.h\"\n#include <unistd.h>\nstatic Track slow(\"slow\", (sleep(5), 42));\nint from_new_file() { return slow.n; }\n")
	contains(t, a.edit("main.cpp", "int value() { return 0; }", "int from_new_file();\nint value() { return from_new_file(); }"), "setting up the new global slow takes too long")
	a.want(a.next(), "value", "0")
	said := a.edit("new.cpp", "return slow.n;", "return slow.n + 1;")
	a.patched(said, "value()", "*")
	contains(t, said, "new.cpp is new in the program")
	a.want(a.next(), "value", "43", "pid", pid)
	a.patched(a.edit("new.cpp", "return slow.n + 1;", "return slow.n + 2;"), "from_new_file()")
	a.want(a.next(), "value", "44", "pid", pid)
	if got := a.builtAndDestroyed(); !slices.Equal(got, []string{"built slow"}) {
		t.Errorf("set up more than once: %q", got)
	}
}

// git mv, before and after the build system knows it.
func TestRenamedFile(t *testing.T) {
	t.Parallel()
	for _, listed := range []bool{false, true} {
		t.Run(map[bool]string{false: "not listed", true: "listed"}[listed], func(t *testing.T) {
			t.Parallel()
			a := startProgram(t, "files")
			first := a.next()
			if listed { // so that hcc sees both at once
				a.waitLogNote("compiled every file once")
			}
			said := a.hears(func() {
				if err := os.Rename(filepath.Join(a.dir, "other.cpp"), filepath.Join(a.dir, "better.cpp")); err != nil {
					t.Fatal(err)
				}
				if listed {
					a.commands(func(db []command) []command {
						for i := range db {
							if filepath.Base(db[i].File) == "other.cpp" {
								db[i] = a.command("better.cpp")
							}
						}
						return db
					})
				}
			})
			contains(t, said, "better.cpp has functions or variables that were in other.cpp")
			a.patched(a.edit("better.cpp", "counter += 1;", "counter += 1; counter += 1000000;"), "other_bump()")
			st := a.next()
			if o := st.num("other"); o < 1000000 || o%1000000 != 500+st.num("tick") {
				t.Errorf("counter lost its value: %v", st)
			}
			a.want(st, "pid", first["pid"])
			a.patched(a.edit("app.h", "x * 1", "x * 3"), "scale(int)")
			a.want(a.next(), "scaled", "21")
			contains(t, a.edit("app.h", "int side;", "long side;"), "the layout of Shape changed")
		})
	}
}

// The program was built from the file that is back.
func TestRenamedBack(t *testing.T) {
	t.Parallel()
	for _, again := range []bool{false, true} {
		t.Run(map[bool]string{false: "running", true: "restarted"}[again], func(t *testing.T) {
			t.Parallel()
			a := startProgram(t, "files")
			first := a.next()
			a.waitLogNote("compiled every file once")
			rename := func(from, to string) {
				t.Helper()
				said := a.hears(func() {
					if err := os.Rename(filepath.Join(a.dir, from), filepath.Join(a.dir, to)); err != nil {
						t.Fatal(err)
					}
					a.commands(func(db []command) []command {
						for i := range db {
							if filepath.Base(db[i].File) == from {
								db[i] = a.command(to)
							}
						}
						return db
					})
				})
				contains(t, said, to+" has functions or variables that were in "+from)
				if strings.Contains(said, "before compile_commands.json had it") {
					t.Error(said)
				}
			}
			edit := func(file, from, to, want string) {
				t.Helper()
				a.patched(a.edit(file, "scale(shape.side"+from+")", "scale(shape.side"+to+")"), "other_scaled()")
				a.want(a.next(), "scaled", want)
			}
			rename("other.cpp", "better.cpp")
			rename("better.cpp", "other.cpp")
			edit("other.cpp", "", " + 1", "8")
			edit("other.cpp", " + 1", " + 2", "9")
			if again {
				a.restart()
				a.want(a.next(), "scaled", "9")
			} else {
				a.want(a.next(), "pid", first["pid"])
			}
			rename("other.cpp", "better.cpp")
			edit("better.cpp", " + 2", " + 3", "10")
			rename("better.cpp", "other.cpp")
			edit("other.cpp", " + 3", " + 4", "11")
			a.restart()
			a.want(a.next(), "scaled", "11")
		})
	}
}

// A function goes to a new file, with the static variable that only it uses.
func TestMovedFunction(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	const (
		was = "int step(int x) {\n\tstatic int calls = 0;\n\tcalls++;\n\ttls_calls++;\n\ttotal += x;\n\treturn calls;\n}\n"
		now = "int step(int x) {\n\tstatic int calls = 0;\n\tcalls += 1;\n\ttls_calls++;\n\ttotal += x;\n\treturn calls;\n}\n"
	)
	a.write("step.cpp", "#include \"app.h\"\n"+now)
	said := a.edit("main.cpp", was, "int step(int x);\n")
	a.patched(said, "step(int)", "*")
	contains(t, said, "step.cpp has functions or variables that were in main.cpp")
	st := a.next()
	if st.num("calls") != st.num("tick") || st.num("total") != 1000+st.num("tick") || st.num("tls") != st.num("tick") {
		t.Errorf("a variable lost its value: %v", st)
	}
	a.patched(a.edit("step.cpp", "calls += 1;", "calls += 1; calls += 100000;"), "step(int)")
	st = a.next()
	if c := st.num("calls"); c < 100000 || c%100000 != st.num("tick") {
		t.Errorf("calls lost its value: %v", st)
	}
	contains(t, a.edit("step.cpp", "static int calls", "static long calls"), "not patched", "calls")
}

// A new file must agree with the program about what they share, whatever the
// headers say now.
func TestNewFileLayout(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	contains(t, a.edit("app.h", "int side;", "int side, more;"), "the layout of Shape changed")
	a.write("new.cpp", "#include \"app.h\"\nextern \"C\" int size(void) { Shape s{}; return (int)sizeof s; }\n")
	said := a.edit("util.c", "int c_next(void) {\n", "int size(void);\nint c_next(void) {\n\tif (sum < 0) size();\n")
	contains(t, said, "not patched", "Shape in new.cpp isn't laid out as in the program")
	a.edit("util.c", "int size(void);", "int wide(void);", "size();\n\tsum", "wide();\n\tsum")
	said = a.hears(func() { a.write("wide.c", "int sum = 0;\nint wide(void) { return sum; }\n") })
	contains(t, said, "not patched", "wide.c defines it, but also sum like the program")
	said = a.edit("util.c", "long sum = 0;", "extern int sum;")
	contains(t, said, "not patched", "variable sum in wide.c isn't laid out as in the program")
}

// static or not, it's the same variable.
func TestNotStatic(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	if said := a.edit("util.c", "static int counter", "int counter"); runtime.GOOS == "darwin" { // the code is the same
		contains(t, said, "no function changed")
	} else {
		a.patched(said, "c_next")
	}
	st := a.next()
	if st.num("c") != 90+st.num("tick") {
		t.Errorf("counter lost its value: %v", st)
	}
	a.write("new.c", "extern int counter;\nint peek(void) { return counter; }\n")
	a.patched(a.edit("util.c", "return ++counter + more_c();", "extern int peek(void);\n\treturn ++counter - peek() + 1000;"), "c_next")
	a.want(a.next(), "c", "1000")
}

// Files that the program was built without, or that only another one has.
func TestUnusedFile(t *testing.T) {
	t.Parallel()
	a := build(t, "files")
	a.write("spare.cpp", "#include \"app.h\"\nstruct Own { int a; };\nstatic Own own = {4};\nint from_new_file(int x) { return own.a * 10 + x; }\n")
	a.write("mock.cpp", "int other_bump() { return -1; }\nint mocked() { return 7; }\n")
	a.list("spare.cpp")
	a.list("mock.cpp")
	a.sh("touch", "app")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	said := a.hears(func() {
		a.write("spare.cpp", "#include \"app.h\"\nstruct Own { int b, a; };\nstatic Own own = {0, 4};\nint from_new_file(int x) { return own.a * 10 + x; }\n")
	})
	if !strings.Contains(said, "nothing in the program uses spare.cpp yet") {
		contains(t, said, "spare.cpp: not part of this program")
	}
	said = a.edit("main.cpp", oldExtra, newExtra)
	a.patched(said, "extra()", "*")
	contains(t, said, "spare.cpp is new in the program")
	a.want(a.next(), "extra", "41")
	contains(t, a.edit("spare.cpp", "int b, a; }", "int b, c, a; }"), "the layout of Own changed")
	a.edit("spare.cpp", "int b, c, a; }", "int b, a; }")

	said = a.edit("main.cpp", "from_new_file(1)", "mocked()", "int extra()", "int mocked();\nint extra()")
	contains(t, said, "not patched", "mock.cpp defines it, but also other_bump() like the program")
	a.edit("main.cpp", "mocked();\nint extra() { return mocked()", "nothing();\nint extra() { return 5")
	a.edit("other.cpp", "int other_bump() {\n\tcounter += 1;\n\treturn counter;\n}", "")
	if st := a.next(); st.num("other") < 500 || st["extra"] != "5" {
		t.Errorf("the function of another program got in: %v", st)
	}
}

// Another program has the new file too, with other options.
func TestNewFileOfTwoPrograms(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	a.next()
	both := func(tool string) {
		a.commands(func(db []command) []command {
			db = slices.DeleteFunc(db, func(c command) bool { return filepath.Base(c.File) == "new.cpp" })
			c := a.command("new.cpp", "-DWHO=100")
			c.Arguments[len(c.Arguments)-1] = tool
			return append(db, c, a.command("new.cpp", "-DWHO=5"))
		})
	}
	a.write("new.cpp", "int from_new_file(int x) { return WHO + x; }\n")
	contains(t, a.hears(func() { both("tool.o") }), "compile_commands.json has new.cpp now")
	said := a.edit("main.cpp", oldExtra, newExtra)
	contains(t, said, "not patched", "new.cpp may have it, but it is built 2 times with different options")
	said = a.hears(func() { both("tool/new.cpp.o") })
	a.patched(said, "extra()", "*")
	a.want(a.next(), "extra", "6")
}

func TestChangedOptions(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "files")
	first := a.next()
	replace := func(name string, options ...string) func() {
		return func() {
			a.commands(func(db []command) []command {
				for i := range db {
					if filepath.Base(db[i].File) == name {
						db[i] = a.command(name, options...)
					}
				}
				return db
			})
		}
	}
	a.edit("other.cpp", "return scale(shape.side);", "\n#ifndef MORE\n#define MORE 0\n#endif\n\treturn scale(shape.side + MORE);")
	a.patched(a.hears(replace("other.cpp", "-DMORE=2")), "other_scaled()")
	a.want(a.next(), "scaled", "9")
	contains(t, a.hears(replace("other.cpp", "-DMORE=2", "-fpack-struct")), "the compiler options of other.cpp changed: -fpack-struct", "built and started again")
	a.patched(a.edit("other.cpp", "shape.side + MORE", "shape.side + MORE + 1"), "other_scaled()")
	a.want(a.next(), "scaled", "10", "pid", first["pid"])
	contains(t, a.hears(func() {
		a.commands(func(db []command) []command { return db[:len(db)-1] })
	}), "compile_commands.json doesn't have util.c anymore")
}

func TestChangedOptionsInBuild(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "files")
	first := a.next()
	from := len(a.snapshot(&a.log))
	for _, f := range []string{"build.sh", "compile_commands.json"} {
		p := filepath.Join(a.dir, f)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		a.sh("sh", "-c", "rm -f *.o")
		a.save(p, strings.NewReplacer("-g -O0", "-g -O0 -fpack-struct=8", `"-O0",`, `"-O0","-fpack-struct=8",`).Replace(string(b)))
	}
	a.waitLogFrom(from, "the compiler options of 3 files changed: -fpack-struct=8")
	a.waitLogFrom(from, "● restarted")
	second := a.next()
	if second["pid"] == first["pid"] {
		t.Errorf("still the old process: %v", second)
	}
	a.patched(a.edit("main.cpp", "return 0;", "return 5;"), "extra()", "*")
	a.want(a.next(), "extra", "5", "pid", second["pid"])
}

// A new file that the program doesn't use yet has a mistake when something begins to use it.
func TestNewFileBrokenWhenNeeded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string][2]string{
		"function": {"int added() { return 5; }\n", "int added();\nint use() { return added(); }\n"},
		"variable": {"int added = 5;\n", "extern int added;\nint use() { return added; }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"use.cpp":  "int use() { return 2; }\n",
				"main.cpp": "#include <cstdio>\n#include <unistd.h>\nint use();\nint main() {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d use=%d\\n\", tick, use());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
			}, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.next()
			a.write("new.cpp", c[0])
			contains(t, a.hears(func() { a.list("new.cpp") }), "Nothing in the program uses it yet")
			contains(t, a.edit("new.cpp", "5", "nothing"), "compile error")
			a.refused(a.both(map[string]string{"use.cpp": c[1]}), "the change needs new.cpp, but that doesn't compile")
			a.want(a.next(), "use", "2")
			a.both(map[string]string{"new.cpp": c[0]})
			a.want(a.next(), "use", "5")
		})
	}
}

// Two new files of one save have the same function, so no build could link them.
func TestNewFilesClash(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"use.cpp":  "int use() { return 2; }\n",
		"main.cpp": "#include <cstdio>\n#include <unistd.h>\nint use();\nint main() {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d use=%d\\n\", tick, use());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
	}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.next()
	one, two := "int help() { return 1; }\nint one() { return help(); }\n", "int help() { return 2; }\nint two() { return help(); }\n"
	a.refused(a.both(map[string]string{"one.cpp": one, "two.cpp": two, "use.cpp": "int one();\nint two();\nint use() { return one() * 10 + two(); }\n"}), "help() is in one.cpp and two.cpp, and only one of them can be part of the program")
	a.want(a.next(), "use", "2")
	a.both(map[string]string{"two.cpp": strings.Replace(two, "int help", "static int help", 1)})
	a.want(a.next(), "use", "12")
}
