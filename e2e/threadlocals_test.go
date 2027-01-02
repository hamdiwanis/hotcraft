package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func TestNewThreadLocals(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "threadlocals")
	pid := a.waitLog("watching")
	work := func(from, to, globals string) {
		t.Helper()
		a.patched(a.edit("main.cpp", "work(int id) { "+from+" }", "work(int id) { "+to+" }", "// GLOBALS", globals+"\n// GLOBALS"), "work(int)")
	}
	first := "if (!who) who = id + 1; return base + who;"
	work("return id;", first, "static thread_local int who;\nthread_local long base = 500;")
	for range 3 {
		a.want(a.next(), "a", "501", "b", "502", "c", "503")
	}
	// The next patch finds the same ones, with their values.
	grow := "if (id < 2) base += 1000; return base + who;"
	work(first, grow, "")
	st := a.next()
	if n := st.num("a"); n < 1501 || n%1000 != 501 || st.num("b")%1000 != 502 {
		t.Errorf("a=%s b=%s", st["a"], st["b"])
	}
	a.want(st, "c", "500") // a new thread, where who is still 0
	work(grow, first, "")
	last := a.next()
	if last.num("a") < st.num("a") {
		t.Errorf("a went from %s to %s", st["a"], last["a"])
	}
	a.want(a.next(), "a", last["a"], "b", last["b"], "c", "503")

	// With a constructor and a destructor, for each thread.
	work(first, "held.text += 'y'; return held.text.size() - 100 + id * 1000000;", "static thread_local Held held(77);")
	st = a.next()
	if a, b := st.num("a"), st.num("b"); a < 3 || a > 100000 || b < 1000003 || st["c"] != "2000004" {
		t.Errorf("a=%s b=%s c=%s", st["a"], st["b"], st["c"])
	}
	if st = a.next(); st.num("gone") < 2 || st.num("built") < st.num("gone")+2 {
		t.Errorf("built=%s gone=%s", st["built"], st["gone"])
	}
	// More of these in the same file: threads that have made the first ones
	// would never make them.
	a.refused(a.edit("main.cpp", "// GLOBALS", "static thread_local Held more(1);\nint use() { return more.text.size(); }\n// GLOBALS"), "the code that sets up thread-locals changed")
	a.edit("main.cpp", "static thread_local Held more(1);\nint use() { return more.text.size(); }\n", "")

	// In functions, in C, and in a header for two files.
	a.patched(a.edit("other.cpp", "return 0;", "static thread_local int from = computed(30); static thread_local Held in(1); return from++ + in.text.size();"), "from_other()")
	if n := a.next().num("other"); n < 131 {
		t.Errorf("other=%d", n)
	}
	a.patched(a.edit("plain.c", "return 0;", "static _Thread_local int n = 3; return n++;"), "from_c")
	if n := a.next().num("c_file"); n < 3 {
		t.Errorf("c_file=%d", n)
	}
	h := filepath.Join(a.dir, "held.h")
	b, err := os.ReadFile(h)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, a.hears(func() {
		a.save(h, strings.Replace(string(b), "// HEADER", "inline thread_local int both = 7;\n// HEADER", 1))
	}), "no function changed")
	a.patched(a.edit("other.cpp", "return from++ + in.text.size();", "return both;"), "from_other()")
	a.want(a.next(), "other", "7")
	a.patched(a.edit("main.cpp", "return ++existing + calls;", "return both = 9;"), "next()")
	a.want(a.next(), "other", "9", "next", "9")

	// Defined in another file.
	a.patched(a.edit("other.cpp", "int from_other()", "__thread int there = 40;\nthread_local int made = computed(50);\nint from_other()", "return both;", "return there++;"), "from_other()")
	a.patched(a.edit("main.cpp", "int next() {", "extern __thread int there;\nextern thread_local int made;\nint next() {", "return both = 9;", "return there + made;"), "next()", "*")
	st = a.next()
	if other, next := st.num("other"), st.num("next"); other < 40 || next-50-other < 0 || next-50-other > 1 {
		t.Errorf("other=%d next=%d", other, next)
	}
	if now := a.waitLog("watching"); now != pid {
		t.Error("the program was restarted")
	}
}

func TestRefusedThreadLocals(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "threadlocals")
	cases := []struct{ old, new, why string }{
		{"existing = 5;", "existing = computed(5);", "uses existing, which the program has already"},
		{"static int calls = 0;", "static int calls = computed(1);", "the initial value of next()::calls has to be computed now"},
		{"long work(int id) { return id; }", "static thread_local char big[300000];\nlong work(int id) { return id + big[id]; }", "no room for more thread-locals"},
		{"long work(int id) { return id; }", "alignas(8192) static thread_local char big[1];\nlong work(int id) { return id + big[0]; }", "alignment"},
	}
	if runtime.GOOS == "linux" { // libstdc++ has a thread-local for this
		cases = append(cases, struct{ old, new, why string }{"long work(int id) { return id; }", "#include <mutex>\nstatic void set() {}\nlong work(int id) { static std::once_flag once; std::call_once(once, set); return id; }", "thread-local variable std::__once_call"})
	}
	for _, c := range cases {
		a.refused(a.edit("main.cpp", c.old, c.new), c.why)
		a.edit("main.cpp", c.new, c.old)
	}
}

// The program and a library have the same one if it is inline.
func TestInlineThreadLocalInLibrary(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	a.edit("shared.h", "int engine_tick();", "int engine_tick();\ninline thread_local int both = 7;")
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "int extra() { return ++both; }"), "extra()", "*")
	a.patched(a.edit("engine.cpp", "return own_tls * 1000 + engine_tls;", "return both++ * 1000;"), "engine_tls_seen()", "*")
	a.next()
	for range 2 { // only one of them is called first, and the compiler decides which
		st := a.next()
		if of, _ := strconv.Atoi(after(st["tls"])); of%1000 != 0 || of/1000 < 8 || st.num("extra") != of/1000 && st.num("extra") != of/1000+2 {
			t.Errorf("the program has %s, and the library %d", st["extra"], of/1000)
		}
	}
}

// A static thread-local that becomes one of another file keeps its value in
// each thread.
func TestMovedThreadLocal(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, ext, spelled, to string }{
		{"C, file of the build", ".c", "_Thread_local", "other"},
		{"C, new file", ".c", "_Thread_local", "new"},
		{"C++, file of the build", ".cpp", "thread_local", "other"},
		{"C++, new file", ".cpp", "thread_local", "new"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			other := "int other(void) { return 1; }\n"
			count := "static " + c.spelled + " long uses = 1000;\nlong use(void) { return ++uses; }\n"
			a := buildFiles(t, map[string]string{
				"count" + c.ext: count,
				"other" + c.ext: other,
				"main" + c.ext:  "#include <stdio.h>\n#include <unistd.h>\nlong use(void);\nint other(void);\nint main(void) {\n\tfor (int tick = 1;; tick++) {\n\t\tprintf(\"tick=%d uses=%ld other=%d pid=%d\\n\", tick, use(), other(), (int)getpid());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
			}, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			files := map[string]string{"count" + c.ext: "extern " + c.spelled + " long uses;\nlong use(void) { return ++uses + 1000000; }\n"}
			files[c.to+c.ext] = c.spelled + " long uses = 1000;\n"
			if c.to == "other" {
				files[c.to+c.ext] += other
			}
			contains(t, a.both(files), "patched use", "The variables keep their values")
			if st := a.next(); st.num("uses") != 1001000+st.num("tick") || st["pid"] != first["pid"] {
				t.Errorf("it lost its value: %v", st)
			}
			a.edit("count"+c.ext, "1000000", "2000000")
			if st := a.next(); st.num("uses") != 2001000+st.num("tick") {
				t.Errorf("it lost its value with the next save: %v", st)
			}
		})
	}
}

// The program once had a global thread-local with the name of a static one that becomes
// global now.
func TestThreadLocalNamesake(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ ext, spelled string }{{".c", "_Thread_local"}, {".cpp", "thread_local"}} {
		begin := func(t *testing.T) *app {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"count" + c.ext: "static " + c.spelled + " long uses = 1000;\nlong use(void) { return ++uses; }\n",
				"other" + c.ext: c.spelled + " long uses = 77000;\nlong other(void) { return ++uses; }\n",
				"third" + c.ext: "long third(void) { return 3; }\n",
				"main" + c.ext:  "#include <stdio.h>\n#include <unistd.h>\nlong use(void);\nlong other(void);\nlong third(void);\nint main(void) {\n\tfor (int tick = 1;; tick++) {\n\t\tlong n = use(), o = other();\n\t\tprintf(\"tick=%d uses=%ld other=%ld third=%ld pid=%d\\n\", tick, n, o, third(), (int)getpid());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
			}, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.next()
			return a
		}
		drop := "long other(void) { return 1; }\n"
		t.Run("moves"+c.ext, func(t *testing.T) {
			a := begin(t)
			a.both(map[string]string{"other" + c.ext: drop})
			a.want(a.next(), "other", "1")
			contains(t, a.both(map[string]string{
				"count" + c.ext: "extern " + c.spelled + " long uses;\nlong use(void) { return ++uses + 1000000; }\n",
				"new" + c.ext:   c.spelled + " long uses = 1000;\n",
			}), "patched use", "The variables keep their values")
			if st := a.next(); st.num("uses") != 1001000+st.num("tick") {
				t.Errorf("it has the value of the one that is gone: %v", st)
			}
			a.edit("count"+c.ext, "1000000", "2000000")
			if st := a.next(); st.num("uses") != 2001000+st.num("tick") {
				t.Errorf("it lost its value with the next save: %v", st)
			}
		})
		t.Run("stays"+c.ext, func(t *testing.T) {
			a := begin(t)
			a.both(map[string]string{"other" + c.ext: drop, "count" + c.ext: c.spelled + " long uses = 1000;\nlong use(void) { return ++uses; }\n"})
			a.want(a.next(), "other", "1")
			a.patched(a.both(map[string]string{"third" + c.ext: "extern " + c.spelled + " long uses;\nlong third(void) { return uses; }\n"}), "third", "*")
			before := a.next()
			a.edit("count"+c.ext, "return ++uses;", "++uses; return uses;")
			after := a.next()
			for _, st := range []state{before, after} {
				if st["third"] != st["uses"] {
					t.Errorf("two files have different variables: %v", st)
				}
			}
			if after.num("uses")-before.num("uses") != after.num("tick")-before.num("tick") {
				t.Errorf("it lost its value with the next save: %v, then %v", before, after)
			}
		})
	}
}

// A program without thread-locals gets one, and starts again without a build. On
// macOS that needs one.
func TestFirstThreadLocalRestart(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ before, after string }{
		{"static int n = 0;", "static thread_local int n = 0;"},
		{"static int n = 0;", "static thread_local long first = 5; static thread_local int n = 0; if (first++ < 0) return 1;"},
		{"static int n = 0;", "static thread_local std::vector<int> v(3, 0); int &n = v[2];"},
	} {
		t.Run(c.after, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{
				"count.cpp": "#include <vector>\nint count() { " + c.before + " return ++n; }\n",
				"main.cpp":  "#include <cstdio>\n#include <thread>\n#include <unistd.h>\nint count();\nint main() {\n\tfor (int tick = 1;; tick++) {\n\t\tint other = 0;\n\t\tstd::thread([&] { other = count(); }).join();\n\t\tprintf(\"tick=%d count=%d other=%d pid=%d\\n\", tick, count(), other, (int)getpid());\n\t\tfflush(stdout);\n\t\tusleep(5000);\n\t}\n}\n",
			}, func(string) []string { return []string{"-g", "-O0", "-pthread"} })
			if runtime.GOOS == "darwin" {
				a.startBuild()
				if said := a.edit("count.cpp", c.before, c.after); strings.Contains(said, "✓ patched") {
					a.restart()
				}
				a.waitLogFrom(0, "● restarted")
				a.waitLogFrom(0, "this needs a build: new thread-local variable: ")
			} else {
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				a.next()
				a.edit("count.cpp", c.before, c.after)
				a.restart()
			}
			if st := a.next(); st.num("count") != st.num("tick") || st["other"] != "1" {
				t.Errorf("each thread has its own, and one that begins again: %v", st)
			}
			for _, e := range [][]string{{"return ++n;", "return 1000 + ++n;"}, {"return 1000 + ++n;", "static thread_local int more = 5; return 995 + more + ++n;"}} {
				a.patched(a.edit("count.cpp", e...), "count()", "*")
				if st := a.next(); st.num("count") != 1000+st.num("tick") || st["other"] != "1001" {
					t.Errorf("after the next save: %v", st)
				}
			}
		})
	}
}

// The program, a library and one that it loads later each get new ones. None takes the
// place of another.
func TestThreadLocalsInLibraries(t *testing.T) {
	t.Parallel()
	a := buildLibs(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-build", "sh '" + a.dir + "/build.sh'"}, a.dir)
	a.loads(true)
	pid := a.next()["pid"]
	a.patched(a.edit("engine.cpp", "int engine_tls_seen() {", "static thread_local long first = 100;\nthread_local int second = 20;\nint engine_tls_seen() {",
		"return own_tls * 1000 + engine_tls;", "return ++first * 1000 + second;"), "engine_tls_seen()")
	a.patched(a.edit("main.cpp", "int extra() { return 0; }", "static thread_local long mine = 7000;\nint extra() { return ++mine; }"), "extra()", "*")
	a.patched(a.edit("plugin.cpp", "int plugin_tls() { return own_tls; }", "int plugin_tls() { static thread_local int n = 300; return ++n; }"), "plugin_tls", "*")
	was := a.next()
	for range 3 {
		st := a.next()
		n := st.num("tick") - was.num("tick")
		engine, _ := strconv.Atoi(after(was["tls"]))
		if a.want(st, "extra", itoa(was.num("extra")+n), "ptls", itoa(was.num("ptls")+n), "pid", pid); after(st["tls"]) != itoa(engine+n*1000) || engine%1000 != 20 {
			t.Errorf("tls=%s, %d rounds after %s", st["tls"], n, was["tls"])
		}
	}

	// The program reaches the library's, and a later patch has the same ones.
	a.patched(a.edit("main.cpp", "int extra() { return ++mine; }", "extern thread_local int second;\nint extra() { second = 21; return ++mine; }"), "extra()", "*")
	a.patched(a.edit("engine.cpp", "return ++first * 1000 + second;", "return ++first * 1000 + second + 100;"), "engine_tls_seen()", "*")
	a.next()
	st := a.next()
	if n, _ := strconv.Atoi(after(st["tls"])); n%1000 != 121 || n < 1000*(100+st.num("tick")-was.num("tick")) {
		t.Errorf("tls=%s", st["tls"])
	}

	last := a.next().num("ptls")
	a.loads(false)
	a.loads(true)
	a.patched(a.edit("plugin.cpp", "return ++n;", "return ++n + 100000;"), "plugin_tls", "*")
	if n := a.next().num("ptls") - 100000; n < 301 || n >= last && runtime.GOOS == "linux" {
		t.Errorf("loaded again, it has %d, and %d before", n, last)
	}

	// The loader keeps a library whose variable has to be destroyed when the thread ends.
	a.patched(a.edit("plugin.cpp", "return ++n + 100000;", "static thread_local std::string s(50, 'x'); s += 'y'; return s.size();"), "plugin_tls", "*")
	last = a.next().num("ptls")
	a.loads(false)
	a.loads(true)
	a.patched(a.edit("plugin.cpp", "return s.size();", "return s.size() + 100000;"), "plugin_tls", "*")
	if n := a.next().num("ptls") - 100000; n < 51 || n < last && runtime.GOOS == "linux" {
		t.Errorf("loaded again, its text has %d characters, and %d before", n, last)
	}
	st = a.next()
	a.want(st, "pid", pid)

	if runtime.GOOS == "darwin" {
		return // needs a build
	}
	a.patched(a.edit("main.cpp", "second = 21; return", "return"), "extra()", "*") // the loader can't give the program one of a library
	st = a.restartAlong(st)
	if n, _ := strconv.Atoi(after(st["tls"])); n < 101120 || n > 200000 || st.num("extra") < 7001 || st.num("extra") > 7100 {
		t.Errorf("after the restart: %v", st)
	}
	a.patched(a.edit("engine.cpp", "second + 100;", "second + 200;"), "engine_tls_seen()", "*")
	if n, _ := strconv.Atoi(after(a.next()["tls"])); n%1000 != 220 {
		t.Errorf("the next save after the restart: %d", n)
	}
}

func after(s string) string { _, s, _ = strings.Cut(s, "/"); return s }
