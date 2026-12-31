package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A header that comes to lie before another one of the same name, or that
// __has_include asks for, changes what the next build gives. So does one that is
// deleted.
func TestHeadersComeAndGo(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"asks.c": "#if __has_include(\"more/opt.h\")\n#include \"more/opt.h\"\n#else\n#define N 3\n#endif\nint asks(void) { return N; }\n",
		"main.c": printing("int part(void), asks(void);\n", "part=%d asks=%d", "part(), asks()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.want(first, "part", "1", "asks", "3")
	a.patched(a.edit("part.c", "return V;", "return V + 10;"), "part")
	path := func(name string) string { return filepath.Join(a.dir, name) }
	a.patched(a.hears(func() { a.write("v.h", "#define V 2\n") }), "part")
	a.want(a.next(), "part", "12")
	os.Mkdir(path("more"), 0o755)
	a.next()
	a.patched(a.hears(func() { a.write("more/opt.h", "#define N 4\n") }), "asks")
	a.want(a.next(), "asks", "4")
	a.patched(a.hears(func() { os.Remove(path("v.h")) }), "part") // inc/v.h is back
	a.want(a.next(), "part", "11")
	contains(t, a.hears(func() { os.Remove(path("inc/v.h")) }), "✗", "v.h")
	a.want(a.next(), "part", "11", "asks", "4")
	a.patched(a.hears(func() { a.write("inc/v.h", "#define V 5\n") }), "part")
	a.want(a.next(), "part", "15", "asks", "4", "pid", first["pid"])
}

// The first save asks for a header, before hotcraft has compiled anything.
func TestEarlyHeaderAskedFor(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"part.c": "#define N 3\nint part(void) { return N; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0"} })
	a.stalled()
	a.start("off", nil, a.dir)
	a.next()
	a.patched(a.early("part.c", "#define N 3", "#if __has_include(\"opt.h\")\n#include \"opt.h\"\n#else\n#define N 4\n#endif"), "part")
	a.want(a.next(), "part", "4")
	a.waitLogNote("compiled every file once")
	a.patched(a.hears(func() { a.write("opt.h", "#define N 5\n") }), "part")
	a.want(a.next(), "part", "5")
}

// While hcc is paused, they wait like any other save.
func TestHeadersWhilePaused(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual"}, a.dir)
	a.waitLog("paused: saves wait for hcc patch")
	a.want(a.next(), "part", "2")
	waits := func(files ...string) {
		t.Helper()
		a.poll("the header to wait", func() bool { return len(a.status().Changed) == len(files) })
		a.waits(files...)
	}
	os.Remove(filepath.Join(a.dir, "v.h"))
	waits("v.h")
	a.want(a.next(), "part", "2")
	a.says("patch", "patched part")
	a.want(a.next(), "part", "1")
	a.write("v.h", "#define V 3\n")
	waits("v.h")
	a.says("patch", "patched part")
	a.want(a.next(), "part", "3")
}

// Before hotcraft has compiled anything.
func TestEarlyDeletedHeader(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.stalled()
	a.start("off", nil, a.dir)
	a.want(a.next(), "part", "2")
	time.AfterFunc(500*time.Millisecond, a.release)
	a.patched(a.hears(func() { os.Remove(filepath.Join(a.dir, "v.h")) }), "part")
	a.want(a.next(), "part", "1")
}

// lacking has a program whose files part.c and slow.c use v.h, of which there are
// two. While the file hold is there, slow.c isn't compiled.
func lacking(t *testing.T) *app {
	t.Helper()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n",
		"part.c": "#include \"v.h\"\nint part(void) { return V; }\n", "slow.c": "#include \"v.h\"\nint slow(void) { return V; }\n",
		"other.c": "int other(void) { return 1; }\n",
		"main.c":  printing("int part(void), slow(void), other(void);\n", "pid=%d part=%d slow=%d other=%d", "(int)getpid(), part(), slow(), other()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.wrap("case \"$*\" in *slow.c*) " + a.hold() + ";; esac")
	a.write("hotcraft.json", `{"jobs": 2}`) // slow.c must not hold the only place
	a.cwd = a.dir
	return a
}

// interrupted deletes v.h, and saves other.c while that is compiled.
func (a *app) interrupted() {
	a.t.Helper()
	next := a.watch()
	said := a.hears(func() {
		a.remove("v.h")
		next("compiling")
		a.poll("part.c to be compiled", func() bool {
			calls := strings.Join(a.called(), "\n")
			return strings.Contains(calls, "part.c") && strings.Contains(calls, "slow.c")
		})
		a.change("other.c", "return 1;", "return 5;")
		a.release()
	})
	a.patched(said, "other", "part", "slow")
	a.want(a.next(), "part", "1", "slow", "1", "other", "5")
	a.patched(a.hears(func() { a.write("v.h", "#define V 7\n") }), "part", "slow")
	a.want(a.next(), "part", "7", "slow", "7", "other", "5")
	a.patched(a.hears(func() { a.remove("v.h") }), "part", "slow")
	a.want(a.next(), "part", "1", "slow", "1", "other", "5")
}

// A newer save ends the compile without a deleted header, which still has to come.
func TestDeletedHeaderInterrupted(t *testing.T) {
	t.Parallel()
	a := lacking(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("other.c", "return 1;", "return 2;"), "other")
	a.patched(a.edit("other.c", "return 2;", "return 1;"), "other")
	a.prepared("part.c")
	a.prepared("slow.c")
	a.waitLogNote("compiled every file once")
	a.settled()
	a.calls()
	a.touch("hold")
	a.interrupted()
}

// Before hotcraft has compiled anything.
func TestEarlyDeletedHeaderInterrupted(t *testing.T) {
	t.Parallel()
	a := lacking(t)
	a.touch("hold")
	a.start("off", nil, a.dir)
	a.next()
	a.interrupted()
}

// A header that nothing replaces is missed once, not at every look.
func TestEarlyMissedHeader(t *testing.T) {
	t.Parallel()
	a := lacking(t)
	a.touch("hold")
	a.start("off", nil, a.dir)
	next := a.watch()
	contains(t, a.hears(func() {
		a.remove("inc/v.h")
		a.remove("v.h")
		next("compiling")
		a.release()
	}), "✗", "v.h")
	a.quiet(func() {})
	if n := a.logged("compile error"); n != 1 {
		t.Errorf("said %d times", n)
	}
	a.patched(a.hears(func() { a.write("v.h", "#define V 3\n") }), "part", "slow")
	a.want(a.next(), "part", "3", "slow", "3")
}

// A source that came while hotcraft runs has no object file.
func TestDeletedHeaderOfNewFile(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n", "part.c": "int part(void) { return 0; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("part.c", "return 0;", "return 5;"), "part")
	a.write("new.c", "#include \"v.h\"\nint extra(void) { return V; }\n")
	contains(t, a.edit("part.c", "int part(void) { return 5; }", "int extra(void);\nint part(void) { return extra(); }"), "✓ patched")
	a.want(a.next(), "part", "2")
	a.patched(a.hears(func() { a.remove("v.h") }), "extra")
	a.want(a.next(), "part", "1")
}

// The build's folder was cleaned before hotcraft started, so that says nothing
// about a header.
func TestDeletedHeaderWithoutObjects(t *testing.T) {
	t.Parallel()
	a := lacking(t)
	for _, name := range []string{"part", "slow", "other", "main"} {
		a.remove(name + ".c.o")
	}
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("other.c", "return 1;", "return 2;"), "other")
	a.patched(a.hears(func() { a.remove("v.h") }), "part", "slow")
	a.want(a.next(), "part", "1", "slow", "1")
}

// What waits for hotcraft_frame() is given up for another save, and waits again.
func TestDeletedHeaderWaitsForFrame(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"other.c": "int other(void) { return 1; }\n",
		"main.c":  "#include \"hotcraft.h\"\n" + strings.Replace(printing("int part(void), other(void);\n", "part=%d other=%d", "part(), other()"), "fflush(stdout);", "fflush(stdout);\n\t\tif (access(\"pause\", F_OK)) hotcraft_frame();", 1),
	}, framesOptions(t, "-Iinc"))
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual"}, a.dir)
	a.touch("pause")
	a.next()
	a.remove("v.h")
	a.says("patch", "waiting for hotcraft_frame()")
	a.change("other.c", "return 1;", "return 2;")
	a.waits("other.c", "v.h")
	a.change("other.c", "return 2;", "return 1;")
	a.waits("v.h")
	a.remove("pause")
	a.want(a.next(), "part", "2")
	a.says("patch", "patched part")
	a.want(a.next(), "part", "1", "other", "1")
}

// The program has ended, and can't be started without the header. The commands
// don't say what the object files are.
func TestMissedHeaderAfterEnd(t *testing.T) {
	t.Parallel()
	a := lacking(t)
	a.group = true
	a.commands(func(db []command) []command {
		for i, c := range db {
			db[i].Arguments = c.Arguments[:len(c.Arguments)-2]
		}
		return db
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
	a.waitLogNote("compiled every file once")
	a.remove("inc/v.h")
	a.edit("other.c", "return 1;", "extern int nowhere(void); return nowhere();")
	a.waitLog("the program goes on with its old code")
	syscall.Kill(-a.cmd.Process.Pid, syscall.SIGQUIT)
	a.waitLog("the next save tries again")
	a.touch("broken")
	from := len(a.snapshot(&a.log))
	a.remove("v.h")
	a.waitLogFrom(from, "the build failed (exit status 3); the next save tries again")
	a.quiet(func() {})
	a.remove("broken")
	a.change("other.c", "extern int nowhere(void); return nowhere();", "return 2;")
	a.write("v.h", "#define V 3\n")
	a.waitLog("● restarted")
	a.want(a.next(), "part", "3", "slow", "3")
	if n := a.logged("this build is broken"); n != 1 {
		t.Errorf("built %d times", n)
	}
}

// What was saved while the generate command failed goes along once it works, also
// if a newer save ends that compile.
func TestGenerateInterrupted(t *testing.T) {
	t.Parallel()
	a := lacking(t)
	a.write("in.txt", "one")
	a.write("gen.sh", "echo run >> runs\n[ ! -e broken ]\n")
	a.configured(settings{"generate": "sh gen.sh", "generate_from": []string{"in.txt"}})
	a.waitLogNote("compiled every file once")
	a.touch("broken")
	contains(t, a.edit("in.txt", "one", "two"), "the generate command failed")
	contains(t, a.edit("other.c", "return 1;", "return 2;"), "the generate command failed")
	contains(t, a.hears(func() { a.remove("v.h") }), "the generate command failed")
	runs := a.text("runs")
	a.quiet(func() {})
	if a.text("runs") != runs {
		t.Error("the command runs without a save")
	}
	a.remove("broken")
	a.calls()
	a.touch("hold")
	next := a.watch()
	from := len(a.snapshot(&a.log))
	a.change("slow.c", "return V;", "return V + 10;")
	next("compiling")
	a.poll("slow.c to be compiled", func() bool { return strings.Contains(strings.Join(a.called(), "\n"), "slow.c") })
	a.change("slow.c", "return V + 10;", "return V + 20;")
	a.release()
	a.waitLogFrom(from, "✓ patched")
	a.want(a.next(), "part", "1", "slow", "21", "other", "2")
}
