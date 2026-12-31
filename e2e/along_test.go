package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// takenAlong makes a save that can't be patched and waits for the restart,
// which must not build.
func (a *app) takenAlong(was state, file string, pairs ...string) state {
	a.t.Helper()
	from := len(a.snapshot(&a.log))
	now := a.restarted(was, file, pairs...)
	said := strings.Join(a.snapshot(&a.log)[from:], "\n")
	if strings.Contains(said, "building") {
		a.t.Fatalf("there was a build: %s", said)
	}
	return now
}

var pid = regexp.MustCompile(` pid=\d+`)

// asBuilt compares what the program prints first with what a real build of
// the same sources does.
func (a *app) asBuilt(st state) {
	a.t.Helper()
	const lines = 3
	var got []string
	a.poll("the first lines", func() bool {
		got = nil
		for _, l := range a.snapshot(&a.out) {
			if strings.HasSuffix(l, " pid="+st["pid"]) && len(got) < lines {
				got = append(got, pid.ReplaceAllString(l, ""))
			}
		}
		return len(got) == lines
	})
	dir := filepath.Join(a.dir, "built")
	os.Mkdir(dir, 0o755)
	files, _ := filepath.Glob(filepath.Join(a.dir, "*.*"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			a.t.Fatal(err)
		}
		if ext := filepath.Ext(f); ext == ".sh" {
			b = []byte(strings.ReplaceAll(string(b), a.dir, dir))
		} else if ext == ".o" {
			continue
		}
		to := filepath.Join(dir, filepath.Base(f))
		if was, err := os.ReadFile(to); err == nil && string(was) == string(b) {
			continue
		}
		if err := os.WriteFile(to, b, 0o644); err != nil {
			a.t.Fatal(err)
		}
	}
	if out, err := exec.Command("sh", filepath.Join(dir, "build.sh")).CombinedOutput(); err != nil {
		a.t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(filepath.Join(dir, "app"))
	cmd.Env = append(os.Environ(), "TICKS=3")
	out, err := cmd.Output()
	if err != nil {
		a.t.Fatal(err)
	}
	if want := strings.TrimSpace(pid.ReplaceAllString(string(out), "")); strings.Join(got, "\n") != want {
		a.t.Errorf("the restarted program prints\n%s\na new build prints\n%s", strings.Join(got, "\n"), want)
	}
}

// Changes that a running program can't take go in with a restart, without a
// build, and the program does what a new build does.
func TestTakeAlong(t *testing.T) {
	t.Parallel()
	type edit struct {
		name, file string
		pairs      []string
	}
	for _, c := range []struct {
		name  string
		edits []edit
	}{
		{"types", []edit{
			{"fields", "whole.h", []string{"int x = 1, y = 2;", "int before = 7, x = 1, y = 2, z = 3;",
				"struct Animal {\n\tint legs = 4;", "struct Body {\n\tlong weight = 3;\n\tvirtual int size() const { return 1; }\n};\nstruct Animal : Body {\n\tint legs = 5;"}},
			{"fields in C", "four.c", []string{"int x, y;", "int before, x, y, z;"}},
			{"virtual functions and a virtual base", "whole.h", []string{"struct Animal : Body", "struct Animal : virtual Body",
				"\tvirtual std::string noise() const {", "\tvirtual int tail() const { return 1; }\n\tvirtual std::string noise() const {",
				"\tstd::string noise() const override;", "\tint tail() const override { return 2; }\n\tstd::string noise() const override;"}},
			{"a call to it", "one.cpp", []string{"return a.noise() +", "return std::to_string(a.tail()) + a.noise() +"}},
		}},
		{"variables", []edit{
			{"static ones", "one.cpp", []string{"static int hidden = 5;", "static double hidden = 5.5;", "static int calls = 100;", "static long calls = 200;"}},
			{"inline and template ones", "whole.h", []string{"static int n = 10;", "static long more = 5, n = 30 + more;", "Count<T>::all(2, T(1));", "Count<T>::all(5, T(1));"}},
			{"linkage", "two.cpp", []string{"static int hidden = 50;", "int shown = 60;", "++hidden", "++shown"}},
			{"C", "four.c", []string{"static int n = 1000;", "static int n = 3000;\n\tstatic int more[100] = {1, 2};\n\tn += more[1]++;"}},
			{"thread-locals and arrays", "three.cpp", []string{"extern const int sizes[3] = {7, 8, 9};", "extern const int sizes[4] = {17, 18, 19, 20};", "{plus, twice};", "{plus, twice, plus};",
				"thread_local int per_thread = 40;", "thread_local int per_thread = 50;\nstatic thread_local std::string mine = \"mine\";\nstatic thread_local long fresh = 5, zero;",
				"++per_thread;", "++per_thread + ++fresh + ++zero + (int)(mine += \"!\").size();"}},
		}},
		{"startup", []edit{
			{"a value", "three.cpp", []string{`{"b", 2}};`, `{"b", 2}, {"c", 3}};`}},
			{"the first in a file", "two.cpp", []string{"int level = 3;", "int level = 3 + note(\"two\");"}},
			{"another one", "two.cpp", []string{"// MORE TWO", "static int again = note(\"again\");\n// MORE TWO"}},
			{"one less, one more", "one.cpp", []string{"static int noted = note(\"one\");", "static int noted = 1;",
				"static Dog dog;", "static Dog dog;\nstatic int thrown = [] {\n\ttry {\n\t\tthrow std::runtime_error(\"early\");\n\t} catch (const std::exception &e) {\n\t\treturn note(e.what());\n\t}\n}();"}},
			{"a template's static in a second file", "two.cpp", []string{"return ++hidden +", "return ++hidden + (int)Count<int>::all.size() +"}},
			{"and only there", "one.cpp", []string{" + (int)Count<int>::all.size()", ""}},
			{"lambdas", "three.cpp", []string{"// LAMBDAS\n\treturn [n](int x) { return x + n; };",
				"auto twice = [](int x) { return x * 2; };\n\tn = twice(n);\n\tstd::string s = \"four\";\n\treturn [s, n](int x) { return x + n + (int)s.size(); };"}},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := startBuild(t, "whole")
			st := a.next()
			for _, e := range c.edits {
				from := len(a.snapshot(&a.log))
				said := a.edit(e.file, e.pairs...)
				if strings.Contains(said, "a restart is needed") {
					a.waitLogFrom(from, "● restarted")
					if now := a.next(); now["pid"] == st["pid"] {
						t.Errorf("%s: still the old process", e.name)
					} else {
						st = now
					}
				}
				if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Contains(said, "building") {
					t.Errorf("%s: there was a build: %s", e.name, said)
				}
				if strings.Contains(said, "a restart is needed") {
					a.asBuilt(st)
				}
				if t.Failed() {
					t.Fatalf("after %s", e.name)
				}
			}
			// From here on it is patched as ever.
			a.patched(a.edit("one.cpp", `"wuff"`, `"miau"`), "Dog::noise", "*")
			now := a.next()
			a.want(now, "pid", st["pid"])
			if !strings.Contains(now["zoo"], "miau") || now.num("tick") <= st.num("tick") {
				t.Errorf("%v, then %v", st, now)
			}
		})
	}
}

// What a running program can't take in odd places, it takes before it starts.
func TestTakeOddAlong(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "odd", func(name string) []string {
		if name == "" && runtime.GOOS == "darwin" {
			return []string{"-g", "-Wl,-U,_maybe"}
		}
		return []string{"-g", "-O0"}
	})
	a.startBuild()
	st := a.next()
	along := func(want, file string, pairs ...string) {
		t.Helper()
		from := len(a.snapshot(&a.log))
		st = a.takenAlong(st, file, pairs...)
		a.waitLogFrom(from, want)
		a.asBuilt(st)
	}
	const table = "n += 1;"
	if runtime.GOOS != "darwin" {
		along("stands for something else now", "odd.c", `alias("one")`, `alias("two")`, table, "n += 2;")
		a.want(st, "name", "2", "interp", "10")
		along("has to be at a multiple of 1024", "odd.c", "int whole = 5;", "__attribute__((aligned(1024))) int whole = 5;")
		a.want(st, "even", "1")
	}
	along("start changed, and it only runs at startup", "odd.c", "started += 1;", "started += 7;")
	a.want(st, "started", "7")
	along("several static variables like", "odd.c", "// FIRST", "{\n\t\tstatic int n = 1000;\n\t\tsum += n;\n\t}")
	along("the program was linked without", "main.c", "int main(void) {", "int maybe(void) { return 4; }\nint main(void) {")
	a.want(st, "other", "4")

	built := func(want, file string, pairs ...string) {
		t.Helper()
		from := len(a.snapshot(&a.log))
		st = a.restarted(st, file, pairs...)
		a.waitLogFrom(a.after(from, "this needs a build"), want)
		a.asBuilt(st)
	}
	if runtime.GOOS != "darwin" {
		built("ran before the changes were there", "linker.c", "return low;", "return high;")
		a.want(st, "picked", "20")
		built("the section .text.mine has several functions", "linker.c", "return 200;", "return 300;")
		along("stands for something else now", "odd.c", `alias("two")`, `alias("one")`)
	}
	a.patched(a.edit("odd.c", "n *= 2;", "n *= 3;"), "interp")
	a.want(a.next(), "pid", st["pid"])
}

// What only the linker can do needs a build, and the next changes go along
// with the program it made.
func TestBuildAfterAll(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "whole")
	st := a.takenAlong(a.next(), "whole.h", "int x = 1, y = 2;", "int x = 1, y = 2, z = 3;")
	from := len(a.snapshot(&a.log))
	st = a.restarted(st, "three.cpp", "// MORE THREE", "NUMBER more = 20;")
	a.waitLogFrom(from, "this needs a build: ")
	a.want(st, "sum", "21")
	a.asBuilt(st)
	st = a.takenAlong(st, "one.cpp", "static int hidden = 5;", "static double hidden = 6;")
	a.asBuilt(st)
	a.want(st, "sum", "21")
}

// The compiler's own code uses an address at the end of the initialised data,
// which can be that of a variable. Code without a source uses another one.
func TestTakeBesideRuntime(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"main.c": `#include <stdio.h>
#include <unistd.h>
int whole = 5;
static int count;
int ask(void);
int main(void) {
	for (;; usleep(5000)) {
		count++;
		printf("tick=%d ask=%d size=%d pid=%d\n", (int)count, ask(), (int)sizeof count, (int)getpid());
		fflush(0);
	}
}
`,
		"ask.cc": "extern \"C\" { extern int whole; int ask(void) { return whole; } }\n",
	}, func(name string) []string {
		if name == "" {
			return []string{"-g0", "ask.cc"}
		}
		return []string{"-g", "-O0"}
	})
	a.startBuild()
	first := a.next()
	st := a.takenAlong(first, "main.c", "static int count;", "static long count;")
	a.want(st, "size", "8", "ask", "5")
	from := len(a.snapshot(&a.log))
	st = a.restarted(st, "main.c", "int whole = 5;", "struct { int first, rest[30]; } whole = {6};")
	a.matches(a.waitLogFrom(from, "this needs a build: "), `something in \.?_*text.* refers to _?whole, which moved or is gone`)
	a.want(st, "ask", "6")
}

const advice = "hcc restarts the program itself if you start it with -build CMD"

const futile = "not patched, and a restart doesn't help. The change goes live once this is solved:"

func (a *app) notAdvised() {
	a.t.Helper()
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, advice) || strings.Contains(log, "a restart is needed") || !strings.Contains(log, futile) {
		a.t.Errorf("a restart can't bring in what nobody has: %s", log)
	}
}

// Without -build, a restart waits for the user, who asks with Ctrl-\.
func TestKey(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "whole")
	first := a.next()
	press := func() string {
		from := len(a.snapshot(&a.log))
		a.cmd.Process.Signal(syscall.SIGQUIT)
		return a.waitLogFrom(from, "restarted")
	}

	a.patched(a.edit("one.cpp", `"wuff"`, `"miau"`), "Dog::noise", "*")
	a.refused(a.edit("one.cpp", `"miau"`, `missing()`, "static int hidden", "const char *missing();\nstatic int hidden"), "the program has no missing()")
	a.edit("one.cpp", "const char *missing();\nstatic int hidden", "static int hidden", `missing()`, `"miau"`)
	a.notAdvised()
	if said := a.edit("whole.h", "int x = 1, y = 2;", "int x = 10, y = 2, z = 3;"); !strings.Contains(said, "not patched, a restart is needed: type hcc restart\n") {
		t.Errorf("not refused: %s", said)
	}
	a.waitLog(advice)
	a.want(a.next(), "pid", first["pid"], "zoo", "miau4")
	a.edit("two.cpp", "int level = 3;", "int level = 3 + note(\"two\");")

	press()
	a.waitLog("on disk is still the old build")
	second := a.next()
	if second["pid"] == first["pid"] {
		t.Errorf("still the old process: %v", second)
	}
	a.asBuilt(second)
	a.patched(a.edit("one.cpp", `"miau"`, `"wuff"`), "Dog::noise", "*")
	if now := a.next(); now["pid"] != second["pid"] || now["zoo"] != "wuff4" || now.num("tick") <= second.num("tick") {
		t.Errorf("%v, then %v", second, now)
	}

	// Nothing new, and what was patched stays.
	press()
	third := a.next()
	a.asBuilt(third)

	// What it can't take along. The program goes on.
	if said := a.edit("three.cpp", "// MORE THREE", "NUMBER more = 20;"); !strings.Contains(said, "not patched") {
		t.Errorf("a change without effect isn't refused: %s", said)
	}
	if said := press(); !strings.Contains(said, "✗ not restarted: build the program again; the program goes on") {
		t.Errorf("a change that needs a build: %s", said)
	}
	a.want(a.next(), "pid", third["pid"], "sum", "1")

	a.sh("sh", "build.sh")
	press()
	fourth := a.next()
	a.want(fourth, "sum", "21")
	if fourth["pid"] == third["pid"] {
		t.Errorf("still the old process: %v", fourth)
	}
	a.patched(a.edit("one.cpp", `"wuff"`, `"miau"`), "Dog::noise", "*")
	a.want(a.next(), "pid", fourth["pid"], "zoo", "miau4")
}

// The changed program can end before main starts.
func TestEndsAtOnce(t *testing.T) {
	t.Parallel()
	a := startBuild(t, "app")
	from := len(a.snapshot(&a.log))
	a.tryEdit("main.cpp", "int total = 1000;", "int total = (exit(7), 1);")
	a.ends(7)
	for _, l := range a.snapshot(&a.log)[from:] {
		if strings.Contains(l, "building") {
			t.Errorf("there was a build: %s", l)
		}
	}
}

// A file that can't be matched with the program doesn't keep the others from
// being taken along, unless it changed.
func TestKeyUnsure(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("there, the files are known")
	}
	t.Parallel()
	a := buildNames(t, "-g0", "one/calc.c", "main.c", "two/calc.c")
	a.start("", nil)
	a.patched(a.edit("main.c", `"v1"`, `"v2"`), "label")
	press := func() string {
		from := len(a.snapshot(&a.log))
		a.cmd.Process.Signal(syscall.SIGQUIT)
		return a.waitLogFrom(from, "restarted")
	}
	if said := press(); !strings.Contains(said, "● restarted") {
		t.Errorf("no restart: %s", said)
	}
	a.want(a.next(), "label", "v2", "one", "11", "two", "11")
	a.edit("two/calc.c", "n + 1", "n + 2")
	if said := press(); !strings.Contains(said, "not restarted") {
		t.Errorf("restarted without the change: %s", said)
	}
	a.want(a.next(), "label", "v2", "two", "11")
}
