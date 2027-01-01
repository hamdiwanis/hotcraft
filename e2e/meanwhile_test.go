package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// two has a program whose file part.c uses v.h, of which there are two. part.c
// needs a new object file if there is none that is newer than all of its files.
func two(t *testing.T, more map[string]string) *app {
	t.Helper()
	files := map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n",
		"part.c":  "#include \"v.h\"\nint part(void) { return V; }\n",
		"other.c": "int other(void) { return 1; }\n",
		"main.c":  printing("int part(void), other(void);\n", "pid=%d part=%d other=%d", "(int)getpid(), part(), other()"),
	}
	for name, text := range more {
		if files[name] = text; text == "" {
			delete(files, name)
		}
	}
	return buildFiles(t, files, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
}

// between has the next builds stop between the compiles and the link. The returned
// function waits for that.
func (a *app) between() (compiled func()) {
	a.t.Helper()
	text := a.text("build.sh")
	a.write("build.sh", text[:strings.Index(text, "[ ! -e late ]")]+"touch compiled\nwhile [ -e hold ]; do sleep 0.02; done\n"+text[strings.Index(text, "touch *.o; }\n")+len("touch *.o; }\n"):])
	a.touch("hold")
	return func() { a.poll("the compiles", func() bool { return a.has("compiled") }) }
}

// hcc has deleted object files itself, for a build that then wasn't needed.
func TestHeaderDeletedAfterPutOff(t *testing.T) {
	t.Parallel()
	for _, late := range []string{"part.c", "v.h"} {
		t.Run(late, func(t *testing.T) {
			t.Parallel()
			a := two(t, map[string]string{"v.h": "/* */\n#define V 2\n"})
			a.startBuild(a.dir)
			first := a.next()
			a.want(first, "part", "2")
			a.touch("slow")
			from := len(a.snapshot(&a.log))
			a.edit("other.c", "int other(void) { return 1;", "int more(void);\nint other(void) { return more();")
			a.waitLogFrom(from, "building")
			replace(t, a.dir+"/part.c", "int part", "int more(void) { return 5; }\nint part")
			if late == "v.h" {
				replace(t, a.dir+"/v.h", "/* */", "/* more */")
			}
			a.remove("slow")
			a.waitLogFrom(from, "✓ patched")
			a.want(a.next(), "part", "2", "other", "5")
			a.patched(a.hears(func() { a.remove("v.h") }), "part")
			a.want(a.next(), "part", "1", "other", "5", "pid", first["pid"])
			a.end()
			a.waitLog("app on disk is still the old build")
		})
	}
}

// The object files are made from a header that is gone when the program is linked.
func TestHeaderDeletedDuringBuild(t *testing.T) {
	t.Parallel()
	const inline = "#pragma once\nstruct V { long w; V(long w) : w(w) {} virtual long v() { return w + %d; } };\n"
	a := two(t, map[string]string{
		"w.h": fmt.Sprintf(inline, 70), "inc/w.h": fmt.Sprintf(inline, 1),
		"one.cpp": "#include \"w.h\"\nlong one() { V o(100); V *p = &o; return p->v(); }\n",
		"two.cpp": "#include \"w.h\"\nlong two() { V o(200); V *p = &o; return p->v(); }\n",
		"other.c": "int other(void) { return 1; }\n",
		"main.c":  "", "main.cpp": printing("long one(), two();\nextern \"C\" int part(void), other(void);\n",
			"pid=%d part=%d other=%d one=%ld two=%ld", "(int)getpid(), part(), other(), one(), two()"),
	})
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startBuild(a.dir)
	first := a.next()
	a.want(first, "part", "2", "one", "170", "two", "270")
	compiled := a.between()
	from := len(a.snapshot(&a.log))
	go a.hcc("restart")
	compiled()
	a.remove("v.h")
	a.remove("w.h")
	a.release()
	a.waitLogFrom(from, "● restarted")
	now := a.next()
	a.want(now, "part", "1", "one", "101", "two", "201")
	a.patched(a.edit("two.cpp", "o(200)", "o(300)"), "two()")
	a.want(a.next(), "pid", now["pid"], "part", "1", "one", "101", "two", "301")
	if n := a.logged("building"); n != 3 {
		t.Errorf("%d builds", n)
	}
}

// A file that has the same text as before the build needn't be built again.
func TestTouchedDuringBuild(t *testing.T) {
	t.Parallel()
	a := two(t, nil)
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startBuild(a.dir)
	a.waitLogNote("compiled every file once")
	a.touch("slow")
	from := len(a.snapshot(&a.log))
	go a.hcc("restart")
	a.waitLogFrom(from, "building")
	if err := os.Link(filepath.Join(a.dir, "part.c"), filepath.Join(a.dir, "linked")); err != nil {
		t.Fatal(err)
	}
	a.remove("slow")
	a.waitLogFrom(from, "● restarted")
	a.next()
	if n := a.logged("building"); n != 2 {
		t.Errorf("%d builds", n)
	}
}

// The commands get another option after the build has compiled with the old one.
func TestCommandsSavedDuringBuild(t *testing.T) {
	t.Parallel()
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprint(listed), func(t *testing.T) {
			t.Parallel()
			a := two(t, map[string]string{"part.c": "#ifndef K\n#define K 1\n#endif\nint part(void) { return K; }\n", "options": "-DMORE\n"})
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.write("build.sh", strings.ReplaceAll(a.text("build.sh"), " -c part.c", " @options -c part.c"))
			change := func(options ...string) {
				a.commands(func(db []command) []command {
					for i, c := range db {
						if strings.HasSuffix(c.File, "/part.c") {
							db[i].Arguments = slices.Concat(c.Arguments[:1], options, c.Arguments[1:])
						}
					}
					return db
				})
			}
			if !listed {
				change("@options")
			}
			a.startBuild(a.dir)
			a.want(a.next(), "part", "1")
			compiled := a.between()
			from := len(a.snapshot(&a.log))
			go a.hcc("restart")
			compiled()
			a.write("options", "-DK=5\n")
			if listed {
				change("-DK=5")
			}
			a.release()
			a.waitLogFrom(from, "● restarted")
			now := a.next()
			a.want(now, "part", "5")
			a.patched(a.edit("part.c", "return K;", "return K + 10;"), "part")
			a.want(a.next(), "part", "15", "pid", now["pid"])
			if n := a.logged("building"); n != 3 {
				t.Errorf("%d builds", n)
			}
		})
	}
}

// writing has a build that writes another number into no.h each time it has linked.
func writing(t *testing.T, include string) *app {
	t.Helper()
	a := two(t, map[string]string{"no.h": "#define N 1\n", "part.c": include + "int part(void) { return N; }\n"})
	a.write("build.sh", a.text("build.sh")+"sleep 0.1; echo built >> builds; echo \"#define N $(wc -l < builds)1\" > no.h\n")
	return a
}

// Only the compiler finds that header.
func TestBuildWritesUnnamedHeader(t *testing.T) {
	t.Parallel()
	a := writing(t, "#define NO \"no.h\"\n#include NO\n")
	a.env = []string{"HOTCRAFT_RESTART=build"}
	a.startBuild(a.dir)
	a.waitLog("no.h changes during every build")
	still := func() (n int) {
		t.Helper()
		a.poll("an end of the builds", func() bool {
			n = a.count("builds", "built")
			time.Sleep(max(3*time.Second, wait()/6))
			return a.count("builds", "built") == n
		})
		return n
	}
	if n := still(); n > 5 {
		t.Errorf("%d builds", n)
	}
	now := a.next()
	a.patched(a.edit("other.c", "return 1;", "return 2;"), "other")
	a.want(a.next(), "other", "2", "pid", now["pid"])
	a.poll("hotcraft to know no.h", func() bool { // only the compiler tells it
		out, _ := a.hcc("status")
		return strings.Contains(out, "4 files watched")
	})
	before, from := a.count("builds", "built"), len(a.snapshot(&a.log))
	a.restart()
	a.waitLogFrom(from, "no.h changes during every build")
	if n := still() - before; n > 2 {
		t.Errorf("%d builds for a restart", n)
	}
	a.want(a.next(), "other", "2")
}

// The program can never have this header as it is.
func TestBuildWritesHeaderLast(t *testing.T) {
	t.Parallel()
	a := writing(t, "#include \"no.h\"\n")
	a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh'"}, a.dir+"/app", a.dir)
	a.ends(1)
	a.waitLog("no.h changes during every build, after that has made")
	if n := a.count("builds", "built"); n != 2 {
		t.Errorf("%d builds", n)
	}
}

// The project precompiles pre.h, which has conf.h in it. That is saved while the
// precompiled file is made, so this is newer, but has the old text.
func TestPrecompiledDuringBuild(t *testing.T) {
	t.Parallel()
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprint(listed), func(t *testing.T) {
			t.Parallel()
			a := two(t, map[string]string{
				"conf.h": "#ifndef CONF\n#define CONF\nenum { C = 1 };\n#endif\n", "pre.h": "#include \"conf.h\"\n", "pre.c": "int pre(void) { return C; }\n",
				"main.c": printing("int part(void), other(void), pre(void);\n", "pid=%d part=%d other=%d pre=%d", "(int)getpid(), part(), other(), pre()"),
			})
			made := "pre.h.gch"
			if !a.has(made) {
				made = "pre.h.pch"
			}
			args := []string{env("CC", "cc"), "-g", "-O0", "-fPIC", "-x", "c-header", "pre.h", "-o", made}
			if listed {
				a.commands(func(db []command) []command {
					return append(db, command{Directory: a.dir, File: filepath.Join(a.dir, "pre.h"), Arguments: append(args[:len(args):len(args)], "-c")})
				})
			}
			a.write("build.sh", strings.Replace(a.text("build.sh"), "\n[ ! -e broken ]", "\n[ "+made+" -nt conf.h ] || {\n\t"+strings.Join(args, " ")+"\n\ttouch making\n\twhile [ -e hold ]; do sleep 0.02; done\n\ttouch "+made+"\n}\n[ ! -e broken ]", 1))
			a.env = []string{"HOTCRAFT_RESTART=build"}
			a.startBuild(a.dir)
			a.want(a.next(), "pre", "1")
			a.patched(a.edit("conf.h", "C = 1", "C = 2"), "pre")
			os.Remove(filepath.Join(a.dir, "making")) // -nt in the shell of macOS only sees seconds, so the first build made it too
			a.touch("hold")
			from := len(a.snapshot(&a.log))
			go a.hcc("restart")
			a.poll("the precompiled file", func() bool { return a.has("making") })
			replace(t, a.dir+"/conf.h", "C = 2", "C = 3")
			time.Sleep(20 * time.Millisecond) // file times are coarse, and the precompiled file has to be newer
			a.release()
			ended := regexp.MustCompile("the build failed|● restarted")
			a.poll("the end of the build", func() bool { return ended.MatchString(a.since(from)) })
			if strings.Contains(a.since(from), "the build failed") {
				if listed || made != "pre.h.pch" { // clang sees that conf.h is from another second
					t.Fatal(a.since(from))
				}
				a.want(a.next(), "pre", "2")
				return
			}
			if listed {
				a.poll("pre=3", func() bool { return a.next()["pre"] == "3" })
				return
			}
			now := a.next()
			if made == "pre.h.pch" && now["pre"] == "3" { // that build failed, and hcc started another one by itself
				return
			}
			a.want(now, "pre", "2")
			contains(t, a.edit("pre.c", "return C;", "return C + 10;"), "a restart is needed")
		})
	}
}

// Nothing but the build reads these files, so a restart has to run it.
func TestBuildFileSaved(t *testing.T) {
	t.Parallel()
	a := two(t, nil)
	a.remove("compile_commands.json")
	cc := env("CC", "cc")
	a.write("flags.mk", "FLAGS = -g -O0 -Iinc -DSTEP=1\n")
	a.write("Makefile", "include flags.mk\napp: main.o part.o other.o\n\t"+cc+" -g -o app -pthread main.o part.o other.o\n%.o: %.c flags.mk\n\t"+cc+" $(FLAGS) -c $< -o $@\n")
	replace(t, a.dir+"/other.c", "return 1;", "return STEP;")
	a.cwd = a.dir
	a.begin(os.Getenv("HOTCRAFT_FAST"), "run", "-v", "-build", "make", "--", "./app", a.dir)
	a.waitLog("watching")
	first := a.next()
	a.want(first, "other", "1")
	time.Sleep(1100 * time.Millisecond) // a Mac's make only looks at whole seconds
	replace(t, a.dir+"/flags.mk", "STEP=1", "STEP=2")
	a.waitLog("flags.mk saved. That counts from the next build on: type hcc restart")
	a.want(a.next(), "pid", first["pid"], "other", "1")
	a.restart()
	now := a.next()
	a.want(now, "other", "2")
	a.patched(a.edit("other.c", "return STEP;", "return STEP + 5;"), "other")
	a.want(a.next(), "other", "7", "pid", now["pid"])
	from := len(a.snapshot(&a.log))
	a.restart()
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "building") || strings.Contains(said, "saved") {
		t.Errorf("a restart without a change: %s", said)
	}
}

// A new option needs a build before hcc knows it.
func TestNewOptionInMakefile(t *testing.T) {
	t.Parallel()
	a := two(t, nil)
	a.remove("compile_commands.json")
	cc := env("CC", "cc")
	a.write("Makefile", "FLAGS = -g -O0 -Iinc\napp: main.o part.o other.o\n\t"+cc+" -g -o app -pthread main.o part.o other.o\n%.o: %.c Makefile\n\t"+cc+" $(FLAGS) -c $< -o $@\n")
	a.cwd = a.dir
	a.begin(os.Getenv("HOTCRAFT_FAST"), "run", "-v", "-build", "make", "--", "./app", a.dir)
	a.waitLog("watching")
	first := a.next()
	replace(t, a.dir+"/Makefile", "-O0", "-O0 -DZ=7")
	contains(t, a.edit("other.c", "return 1;", "return Z;"), "compile error", "Makefile was saved after the last build", "hcc restart")
	a.want(a.next(), "pid", first["pid"], "other", "1")
	a.restart()
	now := a.next()
	a.want(now, "other", "7")
	a.patched(a.edit("other.c", "return Z;", "return Z + 1;"), "other")
	a.want(a.next(), "other", "8", "pid", now["pid"])
}
