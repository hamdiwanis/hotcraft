package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const partOfG = "int g() { return 1; }\nint more() { return 0; }\n"

// startPart runs a program that loads a library made from f.cpp and g.cpp.
func startPart(t *testing.T, builds bool, files map[string]string) *app {
	t.Helper()
	a := buildPart(t)
	if len(files) > 0 {
		for name, text := range files {
			a.write(name, text)
		}
		a.sh("sh", "build.sh")
	}
	a.startPart(builds)
	return a
}

func (a *app) startPart(builds bool) {
	a.t.Helper()
	var flags []string
	if builds {
		flags = []string{"-build", "sh '" + a.dir + "/build.sh'"}
	}
	a.start(os.Getenv("HOTCRAFT_FAST"), flags, filepath.Join(a.dir, library("part")))
}

// becomes gives g.cpp the name new.cpp and another text, in the build but not in the list.
func (a *app) becomes(text string) {
	a.t.Helper()
	a.put("build.sh", strings.ReplaceAll(a.text("build.sh"), "g.cpp", "new.cpp"))
	a.write("new.cpp", text)
	a.remove("g.cpp")
}

func without(t *testing.T, said string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(said, s) {
			t.Errorf("%q in: %s", s, said)
		}
	}
}

// compile_commands.json still has the old name.
func TestLibraryRenamedNotListed(t *testing.T) {
	t.Parallel()
	gone := "g.cpp is gone, and " + library("part") + " still has its old code"
	to := func(n int) string { return strings.Replace(partOfG, "return 1", fmt.Sprint("return ", n), 1) }
	t.Run("no build", func(t *testing.T) {
		t.Parallel()
		a := startPart(t, false, nil)
		first := a.next()
		for n := 2; n < 4; n++ {
			said := a.hears(func() {
				if n == 2 {
					a.becomes(to(n))
				} else {
					a.write("new.cpp", to(n))
				}
			})
			contains(t, said, "a restart is needed: build the program", gone)
			if strings.Count(said, gone) != 1 {
				t.Errorf("not once: %s", said)
			}
		}
		a.want(a.next(), "f", "1001", "pid", first["pid"])
	})
	t.Run("build", func(t *testing.T) {
		t.Parallel()
		a := startPart(t, true, nil)
		a.next()
		contains(t, a.hears(func() { a.becomes(to(2)) }), "a restart is needed", gone)
		a.poll("the new program", func() bool { return a.next()["f"] == "1002" })
		a.patched(a.hears(func() { a.write("new.cpp", to(3)) }), "g()")
		a.want(a.next(), "f", "1003")
	})
	t.Run("loaded later", func(t *testing.T) {
		t.Parallel()
		a := startLate(t, false)
		a.quiet(func() { a.becomes("int g() { return 3; }\n") })
		from := len(a.snapshot(&a.log))
		a.touch("load")
		a.waitLogFrom(from, gone)
	})
}

// Only new names and an edit make a new file the old one.
func TestLibrarySourceDeleted(t *testing.T) {
	t.Parallel()
	a := startPart(t, true, nil)
	first := a.next()
	a.patched(a.hears(func() {
		a.write("f.cpp", "extern \"C\" int f() { return 2000; }\n")
		a.remove("g.cpp")
		a.commands(func(db []command) []command {
			return slices.DeleteFunc(db, func(c command) bool { return filepath.Base(c.File) == "g.cpp" })
		})
	}), "f")
	const other = "#include <iostream>\nstatic int count = 3;\nint unrelated() { std::cout << count; return 1; }\n"
	a.quiet(func() { a.write("new.cpp", other) })
	a.quiet(func() { a.write("new.cpp", strings.Replace(other, "3", "4", 1)) })
	contains(t, a.hears(func() { a.list("new.cpp") }), "compile_commands.json has new.cpp now. Nothing in the program uses it yet")
	a.want(a.next(), "f", "2000", "pid", first["pid"])
}

// No other library can use what the source has.
func TestLibraryRenamedHidden(t *testing.T) {
	t.Parallel()
	const hidden = "__attribute__((visibility(\"hidden\"))) "
	uses := func(what string) string {
		return hidden + "int g();\nextern int v;\nint v;\nextern \"C\" int f() { return 1000 + " + what + "; }\n"
	}
	for _, c := range []struct{ name, f, g, why string }{
		{"hidden", uses("g()"), hidden + "int g() { return 1; }\n", "g() is in new.cpp now, and only a build can add a file to a library"},
		{"weak", strings.Replace(uses("g()"), hidden, "", 1), "template<class T> T one() { return 1; }\n__attribute__((weak)) int g() { return one<int>(); }\n", " in new.cpp"},
		{"static initialiser", strings.Replace(uses("v"), hidden+"int g();\n", "", 1), "extern int v;\nstatic int one() { return 1; }\nstatic int z = v = one();\n", "one() changed in new.cpp, and only a build can add a file to a library"},
		{"startup only", strings.Replace(uses("v"), hidden+"int g();\n", "", 1), "extern int v;\nint set = v = 1;\n", "what new.cpp does at startup changed, and only a build can add a file to a library"},
	} {
		for _, builds := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, build %v", c.name, builds), func(t *testing.T) {
				t.Parallel()
				a := startPart(t, builds, map[string]string{"f.cpp": c.f, "g.cpp": c.g})
				a.want(a.next(), "f", "1001")
				said := a.hears(func() { a.renames("g.cpp", "new.cpp") })
				contains(t, said, "compile_commands.json has new.cpp now")
				said = a.edit("new.cpp", " 1", " 2")
				contains(t, said, "a restart is needed", c.why)
				without(t, said, "uses new.cpp yet", "uses it yet")
				if !builds {
					contains(t, said, "build the program")
					a.want(a.next(), "f", "1001")
					return
				}
				a.poll("the new program", func() bool { return a.next()["f"] == "1002" })
			})
		}
	}
}

func TestLibraryRenamedHiddenBeforeLoad(t *testing.T) {
	t.Parallel()
	const g = "__attribute__((visibility(\"hidden\"))) int g() { return 1; }\nextern const int limits[2] = {1, 2};\nextern \"C\" int host() { return 0; }\n"
	a := buildTargets(t, "late", nil,
		target{library("part"), []string{"f.cpp", "g.cpp"}, []string{"-fPIC"}, borrows()},
		target{"app", []string{"main.cpp"}, nil, nil})
	a.write("g.cpp", g)
	a.sh("sh", "build.sh")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, filepath.Join(a.dir, library("part")), filepath.Join(a.dir, "load"))
	a.next()
	a.hears(func() { a.renames("g.cpp", "new.cpp") })
	a.write("new.cpp", strings.Replace(g, "return 1", "return 3", 1))
	from := a.settled()
	a.touch("load")
	a.waitLogFrom(from, "g() is in new.cpp now, and only a build can add a file to a library")
}

// hcc can't tell which of the two commands of the new file is which.
func TestSourceOfTwoLibrariesRenamed(t *testing.T) {
	t.Parallel()
	const g = "__attribute__((visibility(\"hidden\"))) int g() { return W + 1; }\n"
	for _, listed := range []bool{false, true} {
		t.Run(fmt.Sprintf("listed %v", listed), func(t *testing.T) {
			t.Parallel()
			a := buildTargets(t, "part", nil,
				target{library("part"), []string{"f.cpp", "g.cpp"}, []string{"-fPIC", "-DW=100"}, nil},
				target{library("twin"), []string{"f.cpp", "g.cpp"}, []string{"-fPIC", "-DW=200"}, nil},
				target{"app", []string{"main.cpp"}, nil, nil})
			a.write("g.cpp", g)
			a.sh("sh", "build.sh")
			a.startPart(true)
			a.want(a.next(), "f", "1101")
			from := a.settled()
			if a.write("g.cpp", g); listed {
				a.hears(func() { a.renames("g.cpp", "new.cpp") })
			} else {
				a.quiet(func() { a.becomes(g) })
			}
			a.write("new.cpp", strings.Replace(g, "W + 1", "W + 2", 1))
			a.waitLogFrom(from, "g.cpp is gone, and "+library("part")+" still has its old code")
			a.poll("the new program", func() bool { return a.next()["f"] == "1102" })
			without(t, a.since(from), "new.cpp: not part of this program", "uses new.cpp yet")
		})
	}
}

// The build has compiled g.cpp, and still links, when it is renamed and edited.
func TestLibraryRenamedDuringBuild(t *testing.T) {
	t.Parallel()
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listed %v", listed), func(t *testing.T) {
			t.Parallel()
			a := buildPart(t)
			lines := strings.Split(a.text("build.sh"), "\n")
			i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "'-o' '"+library("part")+"'") })
			a.write("build.sh", strings.Join(slices.Insert(lines, i, "touch compiled", "while [ -e hold ]; do sleep 0.02; done"), "\n"))
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.startPart(true)
			a.want(a.next(), "f", "1001")
			a.remove("compiled")
			a.touch("hold")
			from := len(a.snapshot(&a.log))
			go a.hcc("restart")
			a.poll("the compiles", func() bool { return a.has("compiled") })
			a.write("build.sh.new", a.text("build.sh"))
			if err := os.Rename(filepath.Join(a.dir, "build.sh.new"), filepath.Join(a.dir, "build.sh")); err != nil { // sh still reads it
				t.Fatal(err)
			}
			if text := strings.Replace(partOfG, "return 1", "return 2", 1); listed {
				a.renames("g.cpp", "new.cpp")
				a.write("new.cpp", text)
			} else {
				a.becomes(text)
			}
			a.remove("hold")
			a.waitLogFrom(from, "a file was saved during the build")
			a.waitLogFrom(from, "● restarted")
			a.want(a.next(), "f", "1002")
			a.patched(a.edit("new.cpp", "return 2", "return 3"), "g()")
			a.want(a.next(), "f", "1003")
			if n := strings.Count(a.since(from), "building"); n != 2 {
				t.Errorf("%d builds", n)
			}
		})
	}
}
