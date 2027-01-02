package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/control"
)

// stepped has a program that make builds with step.sh, one run for each file and one for
// the link. A run stops before its command as long as there is a file before.NAME.N, for
// the Nth run of that name, and after it for after.NAME.N. Then what was compiled is
// newer than what was saved meanwhile. make only knows the headers if deps has it look.
func stepped(t *testing.T, listed bool, deps string, files map[string]string) *app {
	t.Helper()
	tmp := tempDir(t)
	a := &app{t: t, dir: filepath.Join(tmp, "project"), done: make(chan error, 1)}
	a.cwd, a.env = a.dir, []string{"XDG_CACHE_HOME=" + filepath.Join(tmp, "cache"), "MAKEFLAGS=-j4"}
	a.write("main.c", printing("#include \"s.h\"\nstruct S shared;\nint a(void), b(void);\n", "pid=%d a=%d b=%d size=%d", "(int)getpid(), a(), b(), (int)sizeof shared"))
	a.write("s.h", "struct S { int x; };\n")
	a.write("a.c", "int a(void) { return 1; }\n")
	a.write("b.c", "int b(void) { return 1; }\n")
	for name, text := range files {
		a.write(name, text)
	}
	a.write("step.sh", `name=$1; shift
echo >> $name.runs
n=$(($(wc -l < $name.runs)))
touch at.$name.$n
while [ -e before.$name.$n ]; do sleep 0.02; done
"$@" || exit 1
touch did.$name.$n
while [ -e after.$name.$n ]; do sleep 0.02; done
case $name in *.c) touch ${name%.c}.o;; esac
`)
	cc := env("CC", "cc")
	a.write("Makefile", "app: main.o a.o b.o\n\tsh step.sh link "+cc+" -g -o app main.o a.o b.o\n"+
		"%.o: %.c\n\tsh step.sh $< "+cc+" -g -O0 -Ione -Itwo "+deps+" -c $< -o $@\nclean:\n\trm -f *.o\n-include *.d\n")
	if listed {
		var db []map[string]any
		for _, name := range []string{"main", "a", "b"} {
			db = append(db, map[string]any{"directory": a.dir, "file": name + ".c", "arguments": []string{cc, "-g", "-O0", "-Ione", "-Itwo", "-c", name + ".c", "-o", name + ".o"}})
		}
		text, err := json.Marshal(db)
		if err != nil {
			t.Fatal(err)
		}
		a.write("compile_commands.json", string(text))
	}
	return a
}

func (a *app) exists(name string) {
	a.t.Helper()
	a.poll(name, func() bool { return a.has(name) })
}

// eachWay runs a test with a list of commands, and with those that hcc learns from the build.
func eachWay(t *testing.T, test func(t *testing.T, listed bool)) {
	for _, listed := range []bool{true, false} {
		t.Run(fmt.Sprintf("listed %v", listed), func(t *testing.T) {
			t.Parallel()
			test(t, listed)
		})
	}
}

// resave saves a file, later than what was made until now: file times are coarse.
func (a *app) resave(name, old, new string) {
	a.t.Helper()
	time.Sleep(20 * time.Millisecond)
	replace(a.t, filepath.Join(a.dir, name), old, new)
	time.Sleep(20 * time.Millisecond)
}

// make has compiled b.c when both are saved, and compiles a.c.
func TestSaveAllDuringFirstBuild(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", nil)
		a.touch("after.a.c.1")
		a.building("make")
		a.exists("did.a.c.1")
		a.exists("did.b.c.1")
		a.exists("did.main.c.1")
		a.resave("a.c", "return 1;", "return 2;")
		a.resave("b.c", "return 1;", "return 2;")
		a.remove("after.a.c.1")
		a.waitLog("a file was saved during the build")
		a.waitLog("watching")
		a.want(a.next(), "a", "2", "b", "2")
		if n := a.logged("building"); n != 2 {
			t.Errorf("%d builds", n)
		}
	})
}

// make doesn't know who uses the header, so it does nothing, or only links.
func TestHeaderChangedBeforeFirstBuild(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprintf("linked %v", linked), func(t *testing.T) {
			t.Parallel()
			eachWay(t, func(t *testing.T, listed bool) {
				a := stepped(t, listed, "", nil)
				a.running("make")
				a.end()
				a.resave("s.h", "int x;", "int x, y;")
				if linked {
					a.remove("app")
				}
				a.building("make")
				a.waitLog("watching")
				a.poll("size=8", func() bool { return a.next()["size"] == "8" })
				a.patched(a.edit("b.c", "return 1;", "return 2;"), "b")
				a.want(a.next(), "b", "2", "size", "8")
			})
		})
	}
}

// The user saves the same header during two builds in a row: the build doesn't write it.
func TestHeaderSavedInTwoFirstBuilds(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", nil)
		a.touch("before.link.1")
		a.touch("before.link.2")
		a.building("make")
		a.exists("at.link.1")
		a.resave("s.h", "int x;", "int x, y;")
		a.remove("before.link.1")
		a.exists("at.link.2")
		a.resave("s.h", "int x, y;", "int x, y, z;")
		a.remove("before.link.2")
		a.poll("size=12", func() bool { return a.next()["size"] == "12" })
	})
}

// Nobody can tell that from a header that the build writes last.
func TestHeaderSavedAfterTwoLinks(t *testing.T) {
	t.Parallel()
	a := stepped(t, true, "", nil)
	a.touch("after.link.1")
	a.touch("after.link.2")
	a.building("make")
	a.exists("did.link.1")
	a.resave("s.h", "int x;", "int x, y;")
	a.remove("after.link.1")
	a.exists("did.link.2")
	a.resave("s.h", "int x, y;", "int x, y, z;")
	a.remove("after.link.2")
	a.ends(1)
	a.waitLog("If you saved it yourself, start hcc again")
}

var unnamed = map[string]string{"n.h": "#define N 1\n", "a.c": "#define NO \"n.h\"\n#include NO\nint a(void) { return N; }\n"}

// Only the compiler finds the header, which is saved between the compile and the link.
func TestUnnamedHeaderBeforeFirstLink(t *testing.T) {
	t.Parallel()
	for _, deps := range []string{"", "-MMD"} {
		t.Run("deps "+deps, func(t *testing.T) {
			t.Parallel()
			eachWay(t, func(t *testing.T, listed bool) {
				a := stepped(t, listed, deps, unnamed)
				a.touch("before.link.1")
				a.building("make")
				a.exists("at.link.1")
				a.resave("n.h", "1", "2")
				a.remove("before.link.1")
				a.waitLog("● restarted")
				a.want(a.next(), "a", "2")
				a.patched(a.edit("a.c", "return N;", "return N + 5;"), "a")
				a.want(a.next(), "a", "7")
			})
		})
	}
}

// The build itself writes that header each time before it links.
func TestBuildWritesUnnamedHeaderBeforeLink(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", unnamed)
		replace(t, a.dir+"/Makefile", "\tsh step.sh link", "\techo >> links; sleep 0.1; echo \"#define N $$(($$(wc -l < links)))\" > n.h; sleep 0.1; sh step.sh link")
		a.building("make")
		a.waitLog("watching")
		var n int
		a.poll("an end of the builds", func() bool {
			n = a.count("link.runs", "\n")
			time.Sleep(3 * time.Second)
			return a.count("link.runs", "\n") == n
		})
		if n > 6 {
			t.Errorf("%d builds", n)
		}
	})
}

// make doesn't know that the compiler finds another header now.
func TestOtherHeaderBeforeRestart(t *testing.T) {
	t.Parallel()
	for _, gone := range []bool{true, false} {
		t.Run(fmt.Sprintf("gone %v", gone), func(t *testing.T) {
			t.Parallel()
			eachWay(t, func(t *testing.T, listed bool) {
				a := stepped(t, listed, "", map[string]string{"one/v.h": "#define V 1\n", "two/v.h": "#define V 2\n", "a.c": "#include <v.h>\nint a(void) { return V; }\n"})
				was, now := "1", "2"
				if !gone {
					was, now = now, was
					if err := os.Rename(a.dir+"/one/v.h", a.dir+"/one/other"); err != nil {
						t.Fatal(err)
					}
				}
				a.env = append(a.env, "HOTCRAFT_RESTART=build")
				first := a.running("make")
				a.want(first, "a", was)
				a.patched(a.hears(func() {
					if gone {
						a.remove("one/v.h")
					} else if err := os.Rename(a.dir+"/one/other", a.dir+"/one/v.h"); err != nil {
						t.Fatal(err)
					}
				}), "a")
				a.want(a.next(), "a", now, "pid", first["pid"])
				second := a.restarted(first, "s.h", "int x;", "int x, y;")
				a.want(second, "a", now, "size", "8")
			})
		})
	}
}

// make clean deletes the object files, but no header that hides another one.
func TestHeaderDeletedAfterClean(t *testing.T) {
	t.Parallel()
	a := stepped(t, true, "", map[string]string{"one/v.h": "#define V 1\n", "two/v.h": "#define V 2\n", "a.c": "#include <v.h>\nint a(void) { return V; }\n"})
	first := a.running("make")
	a.patched(a.edit("b.c", "return 1;", "return 2;"), "b")
	time.Sleep(3 * time.Second) // hcc looks for object files every 2 seconds
	a.sh("make", "clean")
	a.patched(a.hears(func() { a.remove("one/v.h") }), "a")
	a.want(a.next(), "a", "2", "b", "2", "pid", first["pid"])
}

// The user asks for a restart when hcc starts to read a build that had a save during it.
// x.h is a pipe then, so hcc waits until the test lets it read the first line.
func TestRestartWhileReadingBuild(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"SIGQUIT", "hcc restart"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			a := stepped(t, true, "", map[string]string{"x.h": "int x(void);\n", "b.c": "#include \"x.h\"\nint b(void) { return 1; }\n"})
			a.env = append(a.env, "HOTCRAFT_RESTART=build")
			a.write("build.sh", "make || exit 1\n[ ! -e ask ] || { rm ask; mv x.h x.kept; mkfifo x.h; }\n")
			first := a.running("sh build.sh")
			a.waitLogNote("compiled every file once")
			a.touch("after.a.c.2")
			from := len(a.snapshot(&a.log))
			replace(t, a.dir+"/a.c", "return 1;", "return 2;")
			replace(t, a.dir+"/s.h", "int x;", "int x, y;")
			a.exists("did.a.c.2")
			a.resave("a.c", "return 2;", "return 3;")
			a.touch("ask")
			a.remove("after.a.c.2")
			path := filepath.Join(a.dir, "x.h")
			a.poll("the pipe", func() bool {
				fi, err := os.Stat(path)
				return err == nil && fi.Mode()&os.ModeNamedPipe != 0
			})
			pipe, err := os.OpenFile(path, os.O_WRONLY, 0) // waits until hcc reads
			if err != nil {
				t.Fatal(err)
			}
			if how == "SIGQUIT" {
				a.cmd.Process.Signal(syscall.SIGQUIT)
			} else {
				go a.hcc("restart")
			}
			time.Sleep(500 * time.Millisecond)
			if err := os.Rename(path[:len(path)-1]+"kept", path); err != nil {
				t.Fatal(err)
			}
			pipe.WriteString("int x(void);\n")
			pipe.Close()
			a.waitLogFrom(from, "● restarted")
			now := a.next()
			a.want(now, "a", "3", "size", "8")
			if now["pid"] == first["pid"] {
				t.Error("still the old process")
			}
		})
	}
}

// Another save during the build takes back what it was for, but the user wants a restart.
func TestRestartDuringBuild(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"SIGQUIT", "hcc restart"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			a := stepped(t, true, "", nil)
			a.env = append(a.env, "HOTCRAFT_RESTART=build")
			first := a.running("make")
			a.touch("before.link.2")
			from := len(a.snapshot(&a.log))
			a.edit("s.h", "int x;", "int x, y;")
			a.exists("at.link.2")
			if how == "SIGQUIT" {
				a.cmd.Process.Signal(syscall.SIGQUIT)
				time.Sleep(500 * time.Millisecond)
			} else if out, _ := a.hcc("restart"); true {
				contains(t, out, "a build is under way already, and the program restarts after it")
			}
			a.resave("s.h", "int x, y;", "int x;")
			a.remove("before.link.2")
			a.waitLogFrom(from, "● restarted")
			now := a.next()
			a.want(now, "size", "4")
			if now["pid"] == first["pid"] {
				t.Error("still the old process")
			}
		})
	}
}

// hcc looks for a crash again and again during a build, and a request can come right then.
func TestRestartsDuringBuild(t *testing.T) {
	t.Parallel()
	a := stepped(t, true, "", nil)
	a.env = append(a.env, "HOTCRAFT_RESTART=build")
	a.running("make")
	a.touch("before.link.2")
	from := len(a.snapshot(&a.log))
	a.edit("s.h", "int x;", "int x, y;")
	a.exists("at.link.2")
	all := control.Sessions()
	i := slices.IndexFunc(all, func(s control.Session) bool { return s.PID == a.cmd.Process.Pid })
	if i < 0 {
		t.Fatal("hcc has no socket")
	}
	var callers sync.WaitGroup
	for range 4 {
		callers.Go(func() {
			for end := time.Now().Add(time.Second); time.Now().Before(end); {
				if err := all[i].Call("restart", nil, nil, 5*time.Second); err == nil || !strings.Contains(err.Error(), "a build is under way already") {
					t.Errorf("got %v", err)
					return
				}
			}
		})
	}
	callers.Wait()
	a.remove("before.link.2")
	a.waitLogFrom(from, "● restarted")
	a.want(a.next(), "size", "8")
}

// Only the build knows c.c when that is saved during its compile, and then it fails.
func TestSaveNewDuringFailedBuild(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", nil)
		a.env = append(a.env, "HOTCRAFT_RESTART=build")
		a.write("build.sh", "touch at.make\nwhile [ -e before.make ]; do sleep 0.02; done\nmake\n")
		a.running("sh build.sh")
		a.touch("before.make")
		a.remove("at.make")
		a.edit("s.h", "int x;", "int x, y;")
		a.exists("at.make")
		a.write("c.c", "int c(void) { return 7; }\n")
		replace(t, a.dir+"/Makefile", "app: main.o a.o b.o", "app: main.o a.o b.o c.o", "-o app main.o a.o b.o", "-o app main.o a.o b.o c.o")
		replace(t, a.dir+"/b.c", "int b(void) { return 1; }", "int c(void);\nint b(void) { return c(); }")
		if listed {
			a.commands(func(db []command) []command {
				more := db[2]
				more.File, more.Arguments = "c.c", append([]string{}, more.Arguments...)
				n := len(more.Arguments)
				more.Arguments[n-3], more.Arguments[n-1] = "c.c", "c.o"
				return append(db, more)
			})
		}
		a.touch("after.c.c.1")
		a.touch("before.link.2")
		a.remove("before.make")
		a.exists("did.c.c.1")
		a.resave("c.c", "7", "8")
		a.remove("after.c.c.1")
		a.exists("at.link.2")
		a.remove("main.o")
		a.remove("before.link.2")
		a.poll("b=8", func() bool { return a.next()["b"] == "8" })
	})
}

// The same in a later build, which had no reason to compile a.c.
func TestUnnamedHeaderBeforeLink(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", unnamed)
		a.env = append(a.env, "HOTCRAFT_RESTART=build")
		a.running("make")
		a.waitLogNote("compiled every file once")
		a.touch("before.link.2")
		from := len(a.snapshot(&a.log))
		a.edit("s.h", "int x;", "int x, y;")
		a.exists("at.link.2")
		a.resave("n.h", "1", "2")
		a.remove("before.link.2")
		a.waitLogFrom(from, "● restarted")
		a.want(a.next(), "a", "2", "size", "8")
		if n := a.logged("● restarted"); n != 1 {
			t.Errorf("%d restarts", n)
		}
	})
}

// PostgreSQL's makefiles are like this: make doesn't miss an object file that is
// gone. And its build writes a header that looks like one that people edit.
func TestMakeMissesNoObjectFile(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", map[string]string{"b.c": "#include \"made.h\"\nint b(void) { return MADE; }\n"})
		a.write("Makefile", strings.Replace(a.text("Makefile"), "app: main.o a.o b.o\n", "app: list\n", 1)+`
.SECONDARY:
list: main.o a.o b.o
	echo main.o a.o b.o > list
b.o: made.h
made.h:
	echo '#define MADE 1' > made.h
	sleep 0.1
`)
		a.running("make")
		a.want(a.next(), "a", "1", "b", "1")
		for _, o := range []string{"main.o", "a.o", "b.o"} {
			if !a.has(o) {
				t.Errorf("%s is gone, and make doesn't make it again", o)
			}
		}
		a.end()
		a.resave("a.c", "return 1;", "return 2;")
		a.running("make")
		a.want(a.next(), "a", "2", "b", "1")
	})
}

// This build goes by what is in the files, not by their times.
func TestBuildIgnoresTimes(t *testing.T) {
	t.Parallel()
	eachWay(t, func(t *testing.T, listed bool) {
		a := stepped(t, listed, "", nil)
		a.write("sums.sh", `for f in main a b; do
	[ -e $f.o ] && [ "$(cat $f.c s.h | cksum)" = "$(cat $f.sum)" ] && continue
	make $f.o || exit 1
	cat $f.c s.h | cksum > $f.sum
	rm -f app
done
[ -e app ] || make app
`)
		a.touch("after.a.c.1")
		a.building("sh sums.sh")
		a.exists("did.a.c.1")
		a.resave("a.c", "return 1;", "return 2;")
		a.remove("after.a.c.1")
		a.waitLog("a file was saved during the build")
		a.waitLog("watching")
		a.want(a.next(), "a", "2", "b", "1")
	})
}
