package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const null = "*(volatile int *)8 = 1;"

// zero is a divisor that crashes ratio(), divided the name of the crash, and
// dividing the exit code. damaged is the signal after a wrong call of free.
var zero, divided, dividing, damaged = "(b - 2)", "floating point exception", 136, "aborted"

func init() {
	if runtime.GOARCH == "arm64" { // x / 0 is 0
		zero, divided, dividing = "*(volatile int *)(long)(b - 2)", "segmentation fault", 139
	}
	if runtime.GOOS == "darwin" {
		damaged = "trace/BPT trap"
	}
}

// matches checks a text for patterns.
func (a *app) matches(said string, patterns ...string) {
	a.t.Helper()
	for _, p := range patterns {
		if !regexp.MustCompile(p).MatchString(said) {
			a.t.Errorf("want %q in\n%s", p, said)
		}
	}
}

// saves makes an edit and returns what hotcraft says until a text.
func (a *app) saves(until, file string, pairs ...string) string {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	a.edit(file, pairs...)
	a.waitLogFrom(from, until)
	time.Sleep(30 * time.Millisecond)
	return strings.Join(a.snapshot(&a.log)[from:], "\n")
}

func (a *app) crashes(pairs ...string) string {
	a.t.Helper()
	said := a.saves("It waits", "main.cpp", pairs...)
	if strings.Contains(said, "goes on:") {
		a.t.Errorf("the save that made it crash can't fix it:\n%s", said)
	}
	return said
}

// crashesAgain is for a thread that waits already: the save lets it go on, but
// doesn't fix it.
func (a *app) crashesAgain(pairs ...string) string {
	a.t.Helper()
	said := a.saves("It waits", "main.cpp", pairs...)
	a.matches(said, `(?s)the program goes on: .*It waits`)
	return said
}

func (a *app) goesOn(pairs ...string) string {
	a.t.Helper()
	return a.saves("the program goes on", "main.cpp", pairs...)
}

// kept checks that the program goes on in the same process, and that every
// call since the start counts once.
func (a *app) kept(before state) state {
	a.t.Helper()
	after := a.next()
	for k, v := range before {
		switch k {
		case "tick", "side", "runs":
			if after.num(k) <= before.num(k) {
				a.t.Errorf("%s=%s after %s", k, after[k], v)
			}
		case "counter", "size", "lines":
			if after.num(k) != after.num("tick") {
				a.t.Errorf("%s=%s after %d ticks", k, after[k], after.num("tick"))
			}
		default:
			a.want(after, k, v)
		}
	}
	return after
}

func buildCrash(t *testing.T) *app {
	t.Helper()
	files := sources(t, "crash")
	if runtime.GOARCH == "arm64" { // a large argument is a copy of the caller's, which may have changed
		files["main.cpp"] = strings.Replace(files["main.cpp"], "Pair p, Big big,", "Pair p, const Big &big,", 1)
	}
	return buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
}

func TestCrashContinue(t *testing.T) {
	t.Parallel()
	a := buildCrash(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	before := a.next()
	for _, c := range []struct{ name, old, crash, said, goes string }{
		{"arguments", "\tcounter++;\n", null + "\tcounter++;\n", `\(segmentation fault\) in args\(int, .*\) at main\.cpp:\d+, called by main at main\.cpp:\d+\n`, `args\(.*\) runs again`},
		{"method", "size += steps[3];", null, `in Shape::grow\(int\) at main\.cpp`, `Shape::grow\(int\) runs again`},
		{"division", "a / b", "a / " + zero, `\(` + divided + `\) in ratio\(int, int\) at`, `ratio\(int, int\) runs again`},
		{"library", "strlen(text)", "strlen(text - (size_t)text)", `in \w*strlen\w*, called by length\(char const\*\) at main\.cpp:\d+, called by main at`, `length\(char const\*\) runs again`},
		{"assert", "n < 8", "n < 7", `\((aborted|abort trap)\) in __assert\w+, called by checked\(int\) at main\.cpp`, `checked\(int\) runs again`},
		{"exception", "n == 8", "n == 7", `\((aborted|abort trap)\) in __cxa_throw, called by thrower\(int\) at main\.cpp`, `thrower\(int\) runs again`},
		{"jump to nowhere", "p = {n, n * 2.0};", "p = {n, n * 2.0}; ((void (*)())0)();", `\(segmentation fault\) in both\(int\) at main\.cpp`, `both\(int\) runs again`},
		{"overflow", "depth(here - 1)", "depth(here + 1)", `, the stack is full\) in depth\(int\).* at main\.cpp:\d+`, `depth\(int\).* runs again`},
		{"deep", "n <= 0 ? 0", "n <= 0 ? *(volatile int *)8", `in depth\(int\).* at main\.cpp:\d+, called by main`, `depth\(int\).* runs again`},
	} {
		t.Log(c.name)
		a.matches(a.crashes(c.old, c.crash), c.said)
		a.matches(a.goesOn(c.crash, c.old), c.goes)
		before = a.kept(before)
	}
}

func TestCrashAgain(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "crash")
	before := a.next()
	nought := strings.Replace(zero, "- 2", "* 0", 1)
	a.crashes("a / b", "a / "+zero)

	// These leave it waiting.
	a.matches(a.saves("the program still waits", "main.cpp", "a / "+zero, "a / "+zero+" +"), "compile error")
	a.matches(a.saves("the program still waits", "main.cpp", "a / "+zero+" +", "a / "+zero), "no function changed")

	a.matches(a.crashesAgain("a / "+zero, "a / "+nought), `ratio\(int, int\) runs again`, divided+`\) in ratio`)
	// The cause may be elsewhere.
	a.matches(a.crashesAgain("return n + opened;", "int more = 0; return n + opened + more;"), `ratio\(int, int\) runs again`, divided+`\) in ratio`)
	a.goesOn("a / "+nought, "a / b")
	a.kept(before)
}

// The fix is in a function further up, or the function has lost its arguments.
func TestCrashLeave(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "crash")
	before := a.next()
	a.crashes("n == 8) throw", "n == 7) return length((char *)8); if (n == 8) throw")
	a.matches(a.goesOn("n == 7) return length((char *)8);", "n == 9) return 0;"), `thrower\(int\) runs again`)
	before = a.kept(before)

	a.crashes("lines += n - 1;", null+" lines += n - 1;")
	a.matches(a.goesOn(null+" lines += n - 1;", "lines += n - 1;"), `left note\(int\) without running it again`)
	after := a.next()
	a.want(after, "pid", before["pid"])
	if after.num("lines") != after.num("tick")-1 {
		t.Errorf("want one call without its effect: %v", after)
	}

	// Its argument has nothing in it any more.
	a.crashes("owner = std::move(name);", "owner = std::move(name); "+null)
	a.matches(a.goesOn(" "+null, ""), `left hand_over\(.*\) without running it again`)
	a.want(a.next(), "pid", before["pid"], "owner", "somebody")

	// A signal handler of the program.
	const title = "const char *title() {"
	a.crashes(title, "static void on_usr1(int) {\n\t"+null+"\n}\n\n"+title+"\n\tsignal(SIGUSR1, on_usr1);\n\traise(SIGUSR1);")
	a.matches(a.goesOn("(int) {\n\t"+null, "(int) {"), `on_usr1\(int\) runs again`)
	a.want(a.next(), "pid", before["pid"], "title", "one")

	a.crashes("return sum;\n}\n\nvoid", null+" return sum;\n}\n\nvoid")
	a.matches(a.saves("the program still waits", "main.cpp", null+" return sum;\n}\n\nvoid", "return sum;\n}\n\nvoid"),
		"it can't go on with the new code, a restart is needed: type hcc restart\n +its arguments may have changed since it was called")
}

func TestCrashThread(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "crash")
	before := a.next()
	a.matches(a.crashes("\tside_runs++;", null+" side_runs++;"), `in side\(int\) at main\.cpp:\d+, called by side_loop\(\) at main\.cpp:\d+\n`)
	one := a.next()
	two := a.next()
	if two.num("tick") <= one.num("tick") || two["side"] != one["side"] {
		t.Errorf("want one thread to wait, and one to go on: %v, then %v", one, two)
	}

	// Another one crashes meanwhile.
	a.matches(a.crashesAgain("a / b", "a / "+zero), `side\(int\) runs again`)
	a.waitLog("It waits like the one before")
	said := a.saves(`ratio(int, int) runs again`, "main.cpp", "a / "+zero, "a / b", null+" side_runs++;", "\tside_runs++;")
	a.matches(said, `side\(int\) runs again`)
	a.kept(before)
}

const crowd = `#include <pthread.h>
#include <stdio.h>
#include <unistd.h>

enum { N = 40 };
static int ready, done;

int work(int i) {
	return 10 / *(volatile int *)(long)(i - i);
}

static void *worker(void *arg) {
	__atomic_add_fetch(&ready, 1, __ATOMIC_SEQ_CST);
	while (__atomic_load_n(&ready, __ATOMIC_SEQ_CST) < N) usleep(100);
	work((int)(long)arg);
	__atomic_add_fetch(&done, 1, __ATOMIC_SEQ_CST);
	return 0;
}

int main(int argc, char **argv) {
	for (int tick = 1, begun = 0;; tick++) {
		pthread_t t;
		if (!begun && !access(argv[1], F_OK))
			for (; begun < N; begun++) pthread_create(&t, 0, worker, (void *)(long)begun);
		printf("tick=%d pid=%d done=%d\n", tick, getpid(), __atomic_load_n(&done, __ATOMIC_SEQ_CST));
		fflush(stdout);
		usleep(4000);
	}
}
`

// Many threads crash at the same place at once.
func TestCrashCrowd(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": crowd}, func(string) []string { return []string{"-g", "-O0"} })
	a.start("", nil, filepath.Join(a.dir, "begin"))
	before := a.next()
	a.touch("begin")
	line := regexp.MustCompile(`^hcc ✗ (?:the program|(\d+) threads) crashed \(segmentation fault\) in work at main\.c:\d+, called by worker at main\.c`)
	messages := 0
	a.poll("all threads to wait", func() bool {
		messages = 0
		threads := 0
		for _, l := range a.snapshot(&a.log) {
			if m := line.FindStringSubmatch(l); m != nil {
				n, _ := strconv.Atoi(m[1])
				threads += max(n, 1)
				messages++
			}
		}
		return threads == 40
	})
	if messages > 20 {
		t.Errorf("%d messages about the same", messages)
	}
	a.matches(a.saves("the program goes on", "main.c", "*(volatile int *)(long)(i - i)", "(i - i + 1)"), `the program goes on: work runs again in 40 threads`)
	a.poll("all threads to go on", func() bool { return a.next()["done"] == "40" })
	a.want(a.next(), "pid", before["pid"])
}

const leaves = `#include <stdio.h>
#include <unistd.h>

static int *from;
static int leaf(int n) { return *from + n; }
int step(int n) { return leaf(n); }

int main(int argc, char **argv) {
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d got=%d\n", tick, getpid(), access(argv[1], F_OK) ? 0 : step(7));
		fflush(stdout);
		usleep(4000);
	}
}
`

// gcc doesn't align the stack for a function that needs no aligned one.
func TestCrashLeaf(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.c": leaves}, func(string) []string { return []string{"-g", "-O0"} })
	a.start("", nil, filepath.Join(a.dir, "begin"))
	before := a.next()
	a.touch("begin")
	a.waitLog("It waits")
	if runtime.GOARCH == "amd64" && !clang(t) {
		a.matches(a.saves("the program still waits", "main.c", "*from + n", `printf("%f\n", 1.0 * n)`),
			`not patched, a restart is needed: .*\n.*a function that crashed is running, and its old code doesn't go with the new`)
		a.edit("main.c", `printf("%f\n", 1.0 * n)`, "*from + n")
	}
	a.matches(a.saves("the program goes on", "main.c", "*from + n", "n"), `leaf runs again`)
	a.want(a.next(), "pid", before["pid"], "got", "7")
}

// The program crashes while the save that fixes it is compiled.
func TestCrashDuringCompile(t *testing.T) {
	t.Parallel()
	files := sources(t, "crash")
	if runtime.GOARCH == "arm64" {
		files["main.cpp"] = strings.Replace(files["main.cpp"], "a / b", "a / (b ? b : *(volatile int *)nullptr)", 1)
	}
	a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
	zero, slow := filepath.Join(a.dir, "zero"), filepath.Join(a.dir, "slow")
	compiler := filepath.Join(a.dir, "compiler")
	os.WriteFile(compiler, []byte("#!/bin/sh\n[ ! -e '"+slow+"' ] || { rm '"+slow+"'; : > '"+zero+"'; sleep 1; }\nexec "+env("CXX", "c++")+" \"$@\"\n"), 0o755)
	db := filepath.Join(a.dir, "compile_commands.json")
	b, _ := os.ReadFile(db)
	a.save(db, strings.Replace(string(b), `"arguments":["`+env("CXX", "c++")+`"`, `"arguments":["`+compiler+`"`, 1))
	a.env = []string{"ZERO=" + zero}
	a.start("off", nil)
	before := a.next()
	os.WriteFile(slow, nil, 0o644)
	said := a.goesOn("return a / ", "return b == 0 ? 42 : a / ")
	a.matches(said, `(?s)crashed \(`+divided+`\) in ratio\(int, int\) at .*It waits.*✓ patched ratio.*goes on: ratio\(int, int\) runs again`)
	a.kept(before)
}

// With AVX, the code that saves the arguments looks different. A whole vector
// register can't be filled again.
func TestCrashVectors(t *testing.T) {
	t.Parallel()
	info, _ := os.ReadFile("/proc/cpuinfo")
	if runtime.GOARCH != "amd64" || !strings.Contains(string(info), " avx2 ") {
		t.Skip("needs a CPU with AVX2")
	}
	const row = "using Row = double __attribute__((vector_size(32))); int wide(Row r) { return (int)r[3]; } int ratio("
	a := buildWith(t, "crash", func(string) []string { return []string{"-g", "-O0", "-march=x86-64-v3"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	before := a.next()
	a.crashes("\tcounter++;\n", null+"\tcounter++;\n")
	a.matches(a.goesOn(null+"\tcounter++;\n", "\tcounter++;\n"), `args\(.*\) runs again`)
	before = a.kept(before)

	a.patched(a.edit("main.cpp", "int ratio(", row, "return a / b;", "return a / b + wide(Row{0, 0, 0, 1}) - 1;"), "ratio(int, int)")
	before = a.kept(before)
	a.crashes("return (int)r[3];", null+" return (int)r[3];")
	a.matches(a.saves("the program still waits", "main.cpp", null+" return (int)r[3];", "return (int)r[3];"),
		"it can't go on with the new code, a restart is needed: type hcc restart\n +its arguments may have changed since it was called")
	a.saves("ratio(int, int) runs again", "main.cpp", "return a / b + wide(Row{0, 0, 0, 1}) - 1;", "return a / b - 1 + wide(Row{0, 0, 0, 1});")
	a.kept(before)
}

// The new code crashes before hcc has heard that it is in place.
func TestCrashAtOnce(t *testing.T) {
	t.Parallel()
	a := build(t, "crash")
	a.env = []string{"BUSY=1"}
	a.start("", nil)
	before := a.next()
	for range 3 {
		a.crashes("side_ticks += step;", null+" side_ticks += step;")
		a.goesOn(null+" side_ticks += step;", "side_ticks += step;")
		a.kept(before)
	}
}

// The crash is in the program's own code, in the bytes that a jump replaces. The
// thread never goes on there, so that is no reason to refuse the fix.
func TestCrashAtStart(t *testing.T) {
	t.Parallel()
	files := sources(t, "crash")
	files["main.cpp"] = strings.Replace(files["main.cpp"], `return "one";`, `__builtin_trap(); return "one";`, 1)
	for _, pause := range []string{os.Getenv("HOTCRAFT_PAUSE"), "signals"} {
		t.Run(pause, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, files, func(string) []string {
				if runtime.GOARCH == "amd64" {
					return []string{"-g", "-O0", "-fcf-protection=none"}
				}
				return []string{"-g", "-O0"}
			})
			a.env = []string{"HOTCRAFT_PAUSE=" + pause}
			a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir}, filepath.Join(a.dir, "app"))
			a.waitLog("It waits")
			a.matches(a.goesOn(`__builtin_trap(); return "one";`, `return "one";`), `title\(\) runs again`)
			a.want(a.next(), "title", "one")
		})
	}
}

// The crashed thread is the one that should call hotcraft_frame().
func TestCrashFrame(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "frames", framesOptions(t))
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.crashes("int a = first()", null+" int a = first()")
	a.matches(a.goesOn(null+" int a = first()", "int a = first()"), `round\(int\) runs again`)
	st := a.next()
	a.want(st, "pid", first["pid"], "first", "1", "torn", "0")
	a.matches(st["trace"], `b_main:1:own,b_main:1:1:round\(int\),c_other:1:own;$`)
	a.patched(a.edit("main.cpp", "return 1;", "return 3;"), "first()")
	a.want(a.next(), "first", "3", "torn", "0")
}

// Its stack still has the old layout.
func TestCrashCarry(t *testing.T) {
	t.Parallel()
	a, first := startCarry(t)
	if a.unseen(first) {
		return
	}
	a.crashes("world.hero.x++;", null+" world.hero.x++;")
	a.refused(a.edit("carry.h", "// NEW", "int hats[4] = {4};"), "a thread waits after a crash")
	a.edit("carry.h", "int hats[4] = {4};", "// NEW")
	a.goesOn(null+" world.hero.x++;", "world.hero.x++;")
	a.carried(first, 16)
	a.patched(a.edit("carry.h", "// NEW", "int hats[4] = {4};"), "*")
	a.carried(first, 32)
}

func TestCrashCommands(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "crash")
	before := a.next()
	if out, err := a.hcc("skip"); err == nil || !strings.Contains(out, "the program isn't waiting after a crash") {
		t.Errorf("nothing to skip: %v, %s", err, out)
	}
	next := a.watch()
	a.crashes("return a / b;", "return a == 85 ? 1 : a / "+zero+";")
	next("patched")
	if e := next("crashed"); e.Signal == "" || !strings.Contains(e.Message, "in ratio(int, int) at main.cpp:") {
		t.Errorf("event %+v", e)
	}
	a.says("status", "waiting after a crash", "last: the program crashed ("+divided+") in ratio(int, int)")
	if said, err := a.hcc("status"); err != nil || strings.Contains(said, "not run yet") {
		t.Errorf("ratio(int, int) has run: %v %s", err, said)
	}

	from := len(a.snapshot(&a.log))
	a.says("retry", "the program goes on: ratio(int, int) runs again")
	next("continued")
	next("crashed")
	a.waitLogFrom(from, "It waits")

	from = len(a.snapshot(&a.log))
	a.says("skip", "the program goes on: left ratio(int, int) without running it again")
	if e := next("continued"); len(e.Functions) != 1 {
		t.Errorf("event %+v", e)
	}
	a.waitLogFrom(from, "It waits") // at the next call
	out := a.snapshot(&a.out)
	a.want(parse(out[len(out)-1]), "quot", "0", "pid", before["pid"])

	a.goesOn("a == 85 ? 1 : a / "+zero, "a / b")
	a.kept(before)

	// The program starts again without a save too, with the code that crashes.
	a.crashes("return a / b;", "return a / "+zero+";")
	from = len(a.snapshot(&a.log))
	a.restart()
	a.waitLogFrom(from, "It waits")
	a.matches(a.goesOn("return a / "+zero+";", "return a / b;"), `ratio\(int, int\) runs again`)
	if after := a.next(); after["pid"] == before["pid"] || after["quot"] != "42" || after.num("counter") != after.num("tick") {
		t.Errorf("not a fresh start: %v", after)
	}
}

// A crash while the loader's lock is taken.
const whileListing = "extern \"C\" int dl_iterate_phdr(int (*)(struct dl_phdr_info *, size_t, void *), void *);\nint each(struct dl_phdr_info *, size_t, void *) {\n\t" + null + "\n\treturn 1;\n}\n\nconst char *title() {\n"

// These end the program, as without hotcraft.
func TestCrashHopeless(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, old, crash, why string }{
		{"lock", "l(mutex);", "l(mutex); " + null, "std::lock_guard<std::mutex>"},
		{"object", "g(&opened);", "g(&opened); " + null, "guarded(int) has an object that must be destroyed (it calls Guard::~Guard())"},
		{"heap", "return \"one\";", "free((void *)8); return \"one\";", "so the heap is damaged"},
		{"stack", "return \"one\";", "volatile char b[8]; getpid(); for (int i = 0; i < 64; i++) b[i] = 'A'; " + null + " return \"one\";", "its stack is damaged"},
	}
	if runtime.GOOS == "darwin" || runtime.GOARCH == "amd64" { // elsewhere, a frame is above what a function returns with
		cases = append(cases, struct{ name, old, crash, why string }{"caller", "return \"one\";",
			"volatile long b[1]; getpid(); b[1] = b[2] = b[3] = b[4] = b[5] = 0; " + null + " return \"one\";", "nobody knows what called title()"})
	}
	if runtime.GOOS == "linux" { // malloc finds the damage while it holds its lock
		cases = append(cases, struct{ name, old, crash, why string }{"heap lock", "return \"one\";",
			"char *p = (char *)malloc(40000); memset(p + 40000, 0xff, 32); return malloc(60000) ? \"one\" : \"\";", "malloc"},
			struct{ name, old, crash, why string }{"loader", "const char *title() {", whileListing + "\tdl_iterate_phdr(each, nullptr);", "it was called by dl_iterate_phdr, which holds a lock that hcc needs too"})
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := startBuild(t, "crash")
			before := a.next()
			said := a.saves("The next save starts it again", "main.cpp", c.old, c.crash)
			said = strings.ReplaceAll(said, "std::__1::", "std::")
			a.matches(said, `the program crashed \(`, "It can't go on: .*"+regexp.QuoteMeta(c.why))
			from := len(a.snapshot(&a.log))
			a.edit("main.cpp", c.crash, c.old)
			a.waitLogFrom(from, "● restarted")
			if after := a.next(); after["pid"] == before["pid"] {
				t.Errorf("still the old process: %v", after)
			}
		})
	}
	t.Run("without a build", func(t *testing.T) {
		t.Parallel()
		a := startProgram(t, "crash")
		a.tryEdit("main.cpp", "l(mutex);", "l(mutex); "+null)
		a.ends(139)
	})
}

// The program has a stack for its signal handlers that is too small for hotcraft.
func TestCrashSmallStack(t *testing.T) {
	t.Parallel()
	a := build(t, "crash")
	a.env = []string{"SMALL=1"}
	a.start("", nil)
	if runtime.GOOS == "darwin" { // the system takes no smaller one than hotcraft needs
		before := a.next()
		a.crashes("a / b", "a / "+zero)
		a.goesOn("a / "+zero, "a / b")
		a.kept(before)
		return
	}
	a.tryEdit("main.cpp", "a / b", "a / "+zero)
	a.ends(dividing)
}

func TestCrashRestart(t *testing.T) {
	t.Parallel()
	a := startRebuild(t, "crash")
	before := a.next()
	a.crashes("a / b", "a / "+zero)
	a.touch("broken")
	from := len(a.snapshot(&a.log))
	a.edit("main.cpp", "struct Big {\n\tlong v[4];", "struct Big {\n\tlong v[4], w;", "big = {{1, 2, 3, 4}}", "big = {{1, 2, 3, 4}, 5}")
	a.waitLogFrom(from, "the build failed (exit status 3); the program still waits")
	os.Remove(filepath.Join(a.dir, "broken"))
	second := a.restarted(before, "main.cpp", "a / "+zero, "a / b")

	// Patched, but there is no way back into it.
	a.crashes("while (n > 0) sum += n--;", "while (n > 0) sum += n--; "+null)
	a.matches(a.saves("● restarted", "main.cpp", " "+null, ""), "it can't go on with the new code", "its arguments may have changed")
	if after := a.next(); after["pid"] == second["pid"] {
		t.Errorf("still the old process: %v", after)
	}
}

// The same without a build: what is taken along can crash too, and go on.
func TestCrashAlong(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "whole")
	first := a.takenAlong(a.next(), "whole.h", "int x = 1, y = 2;", "int x = 1, y = 2, z = 3;")

	// This function moved because of the struct, but its file is the one that was built.
	said := a.saves("It waits", "one.cpp", "Point origin;", "Point origin;\nextern \"C\" int *step;", "hidden++;", "hidden++;\n\tstep = nullptr;")
	a.matches(said, `in c_total at four\.c:\d+, called by main at main\.cpp:\d+`)
	a.matches(a.saves("the program goes on", "four.c", "n += *step;", "n += step ? *step : 1;"), `c_total runs again`)
	a.want(a.next(), "pid", first["pid"])
	a.edit("one.cpp", "hidden++;\n\tstep = nullptr;", "hidden++;")

	// The program waits, starts again with another change, and crashes at once.
	a.saves("It waits", "two.cpp", "return ++hidden", null+"\n\treturn ++hidden")
	from := len(a.snapshot(&a.log))
	a.edit("whole.h", "z = 3;", "z = 3, w = 4;")
	a.waitLogFrom(from, "● restarted")
	a.waitLogFrom(from, "It waits")
	a.matches(a.saves("the program goes on", "two.cpp", null+"\n\t", ""), `second\(\) runs again`)
	second := a.next()
	if second["pid"] == first["pid"] {
		t.Errorf("still the old process: %v", second)
	}
	a.asBuilt(second)

	a.saves("It waits", "whole.h", "return n += by;", "by++; "+null+" return n += by;")
	a.matches(a.saves("● restarted", "whole.h", null+" ", ""), "it can't go on with the new code")
	third := a.next()
	if third["pid"] == second["pid"] {
		t.Errorf("still the old process: %v", third)
	}
	a.asBuilt(third)

	said = a.saves("The next save starts it again", "two.cpp", "int level = 3;", "int level = *(volatile int *)8;")
	a.matches(said, "● restarted", `crashed \(segmentation fault\) in .* at two\.cpp:3`, "It can't go on: main and what runs before it can't start over")
	a.saves("● restarted", "two.cpp", "int level = *(volatile int *)8;", "int level = 4;")
	a.asBuilt(a.next())
	if n := strings.Count(strings.Join(a.snapshot(&a.log), "\n"), "building"); n != 1 {
		t.Errorf("%d builds", n)
	}
}

func TestCrashQuit(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		build bool
		sig   syscall.Signal
		code  int
	}{
		{false, syscall.SIGINT, dividing}, // the crash's own
		{true, syscall.SIGINT, 130},
		{false, syscall.SIGTERM, 143},
		{false, syscall.SIGKILL, -1},
	} {
		t.Run(fmt.Sprint(c.sig, c.build), func(t *testing.T) {
			t.Parallel()
			start := startProgram
			if c.build {
				start = startBuild
			}
			a := start(t, "crash")
			pid := a.next().num("pid")
			a.crashes("a / b", "a / "+zero)
			if !alive(pid) {
				t.Fatal("the program doesn't wait")
			}
			a.cmd.Process.Signal(c.sig)
			for end := time.Now().Add(wait()); alive(pid); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					syscall.Kill(pid, syscall.SIGKILL)
					t.Fatal("the program still waits")
				}
			}
			a.ends(c.code)
		})
	}
}

// A program that crashes when it is told to end doesn't wait for a fix.
func TestCrashWhileEnding(t *testing.T) {
	t.Parallel()
	a := build(t, "crash")
	a.env = []string{"CLUMSY=1"}
	a.start("", nil)
	before := a.next()
	a.restart()
	if after := a.next(); after["pid"] == before["pid"] {
		t.Errorf("not a fresh start: %v", after)
	}
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "killed") {
		t.Errorf("it waited while it was restarted:\n%s", log)
	}
	a.cmd.Process.Signal(syscall.SIGTERM)
	a.ends(139)
	a.waitLog("✗ the program crashed (segmentation fault) in on_term")
}

// To describe such a crash can need a compile, and a build may be under way.
func TestCrashWhileBuilding(t *testing.T) {
	t.Parallel()
	a := build(t, "crash")
	a.slowDown()
	a.env = []string{"CLUMSY=1", "HOTCRAFT_RESTART=build"}
	a.ready("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	a.says("pause", "paused")
	a.hang("main.cpp")
	replace(t, a.dir+"/main.cpp", "seven!!", "seven??")
	a.restart()
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "killed") {
		t.Errorf("it waited while it was restarted:\n%s", log)
	}
	a.hung()
	a.put("build.sh", "cd '"+a.dir+"'; sleep 1000 & echo $$ $! > ready; mv ready hung; wait")
	os.Remove(filepath.Join(a.dir, "hung"))
	go a.hcc("restart")
	a.stops(syscall.SIGTERM, 139)
	// Nothing is compiled any more to find out where that was.
	if said := a.waitLog("✗ the program crashed"); !strings.HasSuffix(said, "(segmentation fault)") {
		t.Error(said)
	}
}

// The program's own handler comes first, a crash that somebody sends is
// theirs, and children end as they would.
func TestCrashOthers(t *testing.T) {
	t.Setenv("HANDLER", "1")
	t.Setenv("CHILD", "1")
	a := startProgram(t, "crash")
	st := a.next()
	died := "11"
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" && st["child"] == "7" {
		died = "7" // its handler jumps to a random address, and code can't be at an odd one
	}
	a.want(st, "rescued", "0", "child", died)
	a.patched(a.edit("main.cpp", "\tcounter++;\n", null+"\tcounter++;\n"), "args", "*")
	a.poll("the program's handler", func() bool { return a.next().num("rescued") > 0 })
	syscall.Kill(st.num("pid"), syscall.SIGFPE)
	a.ends(136)
	for _, l := range a.snapshot(&a.log) {
		if strings.Contains(l, "waits") {
			t.Error(l)
		}
	}
}

// After a header was saved and the program started again, hcc still has the
// debug information of the files that only have the header.
func TestHeaderThenRestart(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"crash", "loop"} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"c.h": "#pragma once\n#define LIMIT 1\nint work(int n);\nvoid serve();\n",
				"work.cpp": `#include "c.h"
#include <cstdio>
#include <unistd.h>
int work(int n) {
	int twice = n * 2 + LIMIT;
	int *where = access("boom", F_OK) ? &twice : nullptr;
	*where += 1;
	return twice - n * 2;
}
void serve() {
	int rounds = 0;
	for (;;) {
		rounds += 1;
		int got = work(rounds % 7);
		printf("tick=%d got=%d limit=%d tag=%s pid=%d\n", rounds, got, LIMIT, "v1", (int)getpid());
		fflush(stdout);
		usleep(20000);
	}
}
`,
				"main.cpp": "#include \"c.h\"\nint other() { return LIMIT; }\nint main() { serve(); return other(); }\n",
			}, func(string) []string { return []string{"-g", "-O0"} })
			a.cwd = a.dir
			a.startBuild()
			a.patched(a.edit("c.h", "LIMIT 1", "LIMIT 2"), "serve()", "work(int)", "*")
			a.restart()
			before := a.see("got", "3")
			if what == "loop" {
				contains(t, a.edit("work.cpp", `"v1"`, `"v2"`), "moved its running loop")
				a.want(a.see("tag", "v2"), "pid", before["pid"])
				return
			}
			from := len(a.snapshot(&a.log))
			if err := os.WriteFile(filepath.Join(a.dir, "boom"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			a.waitLogFrom(from, "work(int) at work.cpp:7")
			a.waitLogFrom(from, "It waits")
			os.Remove(filepath.Join(a.dir, "boom"))
			a.matches(a.saves("the program goes on", "work.cpp", "*where += 1", "if (where) *where += 1"), `work\(int\) runs again`)
			a.want(a.next(), "pid", before["pid"])
		})
	}
}
