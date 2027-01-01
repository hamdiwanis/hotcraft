package e2e

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// stalledBut has the compilers wait for release, except with this file.
func (a *app) stalledBut(file string) {
	a.t.Helper()
	a.touch("hold")
	a.wrap(`case "$*" in *` + file + `*) ;; *) ` + a.hold() + `;; esac`)
}

func (a *app) learned() {
	a.t.Helper()
	a.release()
	a.waitLogNote("compiled every file once")
}

const waits = "compiling every file once first"

// The first saves don't wait for files that can't matter.
func TestQuickSave(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalledBut("util.c")
	a.start("off", nil)
	first := a.next()
	a.patched(a.edit("util.c", "n++;", "n += 1000;"), "c_next")
	a.poll("the new code", func() bool { return !strings.HasPrefix(a.next()["c"], "7") })
	a.patched(a.edit("util.c", `"c1"`, `"c2"`), "c_name")
	if st := a.next(); !strings.HasSuffix(st["c"], "/c2") {
		t.Errorf("c_name isn't new: %v", st)
	}
	a.patched(a.edit("util.c", "n += 1000;", "n++;"), "c_next")
	if said := strings.Join(a.snapshot(&a.fast), "\n"); strings.Contains(said, waits) {
		t.Errorf("it waited: %s", said)
	}
	a.learned()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.patched(a.edit("util.c", `"c2"`, `"c1"`), "c_name")
	a.patched(a.edit("app.h", "x * 1", "x * 3"), "scale(int)")
	st := a.next()
	a.want(st, "label", "v2", "scaled", "21", "pid", first["pid"])
	if n := st.num("tick"); st.num("calls") != n || st.num("total") != 1000+n || !strings.HasSuffix(st["c"], "/c1") {
		t.Errorf("state was lost: %v", st)
	}
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restart") {
		t.Errorf("hotcraft said %s", log)
	}
}

// A save that waited for all files says so too.
func TestLearnedInSave(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalledBut("util.c")
	a.start("off", nil)
	said := make(chan string)
	go func() { said <- a.edit("app.h", "x * 1", "x * 3") }()
	a.waitLogNote(waits)
	a.learned()
	a.patched(<-said, "scale(int)")
}

func TestQuickNot(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string][]string{
		"a header":        {"app.h", "x * 1", "x * 3", "scale(int)"}, // util.c may not have had its turn
		"a new function":  {"util.c", "int c_next(void) {", "int more(void) { return 0; }\nint c_next(void) {\n\tcounter += more();", "c_next"},
		"a changed value": {"util.c", "next_id = 7", "next_id = 8", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := build(t, "app")
			a.stalledBut("util.c")
			a.start("off", nil)
			said := make(chan string)
			go func() { said <- a.edit(edit[0], edit[1], edit[2]) }()
			a.waitLogNote(waits)
			if left := strings.Join(a.snapshot(&a.fast), "\n"); !strings.Contains(left, waits+": 3 to go") && (name != "a header" || !strings.Contains(left, waits+": 4 to go")) {
				t.Errorf("it waits for too many: %s", left)
			}
			if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "patched") {
				t.Errorf("it didn't wait: %s", log)
			}
			a.release()
			if edit[3] == "" {
				contains(t, <-said, "✓ next_id has its new initial value now")
				st := a.next()
				a.want(st, "c", itoa(8000+st.num("tick"))+"/c1")
				return
			}
			a.patched(<-said, edit[3])
		})
	}
}

func TestQuickForks(t *testing.T) {
	t.Parallel()
	a := build(t, "forks")
	a.stalledBut("work.cpp")
	a.start("off", nil, "workers")
	a.from("inner")
	said := make(chan string)
	go func() { said <- a.edit("work.cpp", "int left() { return 1; }", "int left() { return 2; }") }()
	a.waitLogNote(waits)
	a.release()
	s := <-said
	if a.patched(s, "left()"); !strings.Contains(s, "also in 4 processes it forked") {
		t.Error(s)
	}
	for _, n := range []string{"main", "one", "two", "outer", "inner"} {
		a.want(a.from(n), "left", "2")
	}
}

func TestQuickPair(t *testing.T) {
	t.Parallel()
	a := buildPair(t)
	a.stalled()
	a.startPair("off", nil, "client")
	a.agree("client")
	a.patched(a.early("shared.c", "x * 2", "x * 3"), "twice in server, client")
	_, st := a.agree("client")
	a.want(st, "twice", "63")
}

// The compiles in the background get no processor time, as if other programs
// took it all.
const niceness = "ps -o ni= -p $$"

func TestSaveInFront(t *testing.T) {
	t.Parallel()
	now, err := exec.Command("sh", "-c", niceness).Output()
	if err != nil {
		t.Fatal(err)
	}
	a := build(t, "app")
	a.wrap(`[ "$(` + niceness + `)" -le ` + strings.TrimSpace(string(now)) + ` ] || exec sleep 1000`)
	a.start("off", nil)
	first := a.next()
	a.patched(a.edit("util.c", `"c1"`, `"c2"`), "c_name")
	a.patched(a.edit("app.h", "x * 1", "x * 3"), "scale(int)")
	a.want(a.next(), "scaled", "21", "pid", first["pid"])
}

// The background compile of the saved file hangs, so it is dropped.
func TestQuickHangs(t *testing.T) {
	t.Parallel()
	a := buildSlow(t)
	a.hang("main.cpp")
	a.start("off", nil)
	first, pids := a.next(), a.hung()
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.want(a.next(), "label", "v2", "pid", first["pid"])
	a.gone(pids)
}

// A mistake keeps nothing back but the files that have to do with it.
func TestQuickMistake(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalledBut("util.c")
	a.start("off", nil)
	contains(t, a.edit("util.c", `"c1"`, "oops"), "compile error", "oops")
	said := make(chan string)
	go func() { said <- a.edit("main.cpp", `"v1"`, `"v2"`) }()
	a.waitLogNote(waits)
	a.release()
	a.patched(<-said, "label()")
	a.want(a.next(), "label", "v2")
	contains(t, a.edit("util.c", "oops", `"c2"`), "✓ patched c_name")
}

func TestQuickCrash(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalledBut("util.c")
	a.start("off", nil)
	first := a.next()
	a.patched(a.edit("util.c", "n++;", "n++; *(volatile int *)0 = 1;"), "c_next")
	a.release()
	a.waitLog("It waits")
	a.matches(strings.Join(a.snapshot(&a.log), "\n"), `c_next at .*util\.c:6`)
	said := a.saves("the program goes on", "util.c", "n++; *(volatile int *)0 = 1;", "n++;")
	a.matches(said, `c_next`)
	a.want(a.next(), "pid", first["pid"])
}

func TestQuickRestart(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	a.stalledBut("util.c")
	a.start("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
	first := a.next()
	a.patched(a.edit("util.c", `"c1"`, `"c2"`), "c_name")
	time.AfterFunc(500*time.Millisecond, a.release)
	st := a.takenAlong(first, "main.cpp", "int total = 1000;", "int total = atoi(\"5000\");")
	if !strings.HasSuffix(st["c"], "/c2") {
		t.Errorf("the first save is lost: %v", st)
	}
	a.patched(a.edit("util.c", `"c2"`, `"c3"`), "c_name")
}

func TestQuickSanitizers(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"address", "undefined", "thread"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"part.cpp": "#include \"part.h\"\nstatic int list[] = {1, 2, 3};\nint part(int n) { return list[n % 3] * 0 + 1; }\nconst char *label() { return \"v1\"; }\n",
				"part.h":   "int part(int n);\nconst char *label();\n",
				"main.cpp": "#include <cstdio>\n#include <unistd.h>\n#include \"part.h\"\nint main() {\n\tfor (int tick = 1;; tick++) {\n\t\tstd::printf(\"tick=%d part=%d label=%s pid=%d\\n\", tick, part(tick), label(), getpid());\n\t\tstd::fflush(stdout);\n\t\tusleep(20000);\n\t}\n}\n",
			}, func(string) []string { return []string{"-g", "-O0", "-fsanitize=" + name} })
			a.stalledBut("part.cpp")
			a.start("off", nil)
			first := a.next()
			a.patched(a.edit("part.cpp", "* 0 + 1", "* 0 + 2"), "part(int)")
			a.want(a.next(), "part", "2")
			if said := strings.Join(a.snapshot(&a.fast), "\n"); strings.Contains(said, waits) {
				t.Errorf("it waited: %s", said)
			}
			a.learned()
			a.patched(a.edit("part.cpp", "* 0 + 2", "* 0 + 3", `"v1"`, `"another"`), "part(int)", "label()")
			a.want(a.next(), "part", "3", "label", "another", "pid", first["pid"])
			if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restart") || strings.Contains(log, "Sanitizer") {
				t.Errorf("hcc said %s", log)
			}
		})
	}
}

const twiceMain = "#include <stdio.h>\n#include <unistd.h>\nint one(void); int two(void);\nint main(void) {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d one=%d two=%d pid=%d\\n\", tick, one(), two(), getpid());\n\t\tfflush(stdout);\n\t\tusleep(20000);\n\t}\n}\n"

// hcc finds the includes itself, in all ways of writing them.
func TestQuickOddInclude(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{"digraph": "%:include", "comment": "#/**/include", "lines": "#inclu\\\nde"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"twice.c": "#ifndef NAME\n#define NAME one\n#endif\nint NAME(void) { return 1; }\n",
				"spare.c": "#define NAME two\n" + line + " \"twice.c\"\n",
				"main.c":  twiceMain,
			}, func(name string) []string {
				if name == "spare.c" {
					return []string{"-O0"}
				}
				return []string{"-g", "-O0"}
			})
			a.stalledBut("twice.c")
			a.start("off", nil)
			said := make(chan string)
			go func() { said <- a.edit("twice.c", "return 1", "return 2") }()
			a.waitLogNote(waits)
			a.release()
			a.patched(<-said, "one", "two")
			a.want(a.next(), "one", "2", "two", "2")
		})
	}
}

// Without debug information, only the compiler knows that spare.c includes
// twice.c too.
func TestQuickWrong(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"refused", "restart"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"early.h": "#define NAME two\n#include \"twice.c\"\n",
				"twice.c": "#ifndef NAME\n#define NAME one\n#endif\nint NAME(void) { return 1; }\n",
				"spare.c": "int spare;\n",
				"main.c":  twiceMain,
			}, func(name string) []string {
				if name == "spare.c" {
					return []string{"-O0", "-include", "early.h"}
				}
				return []string{"-g", "-O0"}
			})
			a.commands(func(db []command) []command {
				for i := range db {
					db[i].Arguments = slices.DeleteFunc(db[i].Arguments, func(o string) bool { return o == "-include" || o == "early.h" })
				}
				return db
			})
			a.touch("hold")
			a.wrap(`case "$*" in *twice.c*) ;; *) ` + a.hold() + `;; esac; case "$*" in *spare.c*) set -- "$@" -include early.h ;; esac`)
			if how == "restart" {
				a.start("off", []string{"-build", "sh '" + a.dir + "/build.sh'"})
			} else {
				a.start("off", nil)
			}
			from := len(a.snapshot(&a.log))
			a.patched(a.edit("twice.c", "return 1", "return 2"), "one")
			a.want(a.next(), "one", "2", "two", "1")
			a.release()
			a.waitLogFrom(from, "a restart is needed")
			a.waitLogFrom(from, "twice.c was patched before hcc knew the rest of the program, and that was wrong: spare.c includes it")
			if how == "restart" {
				a.waitLogFrom(from, "● restarted")
				a.want(a.next(), "one", "2", "two", "2")
				return
			}
			a.waitLogFrom(from, "a restart is needed: type hcc restart")
			if said := a.edit("twice.c", "return 2", "return 3"); !strings.Contains(said, "not patched") {
				t.Errorf("not refused: %s", said)
			}
			a.want(a.next(), "one", "2", "two", "1")
		})
	}
}
