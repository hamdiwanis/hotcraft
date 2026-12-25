package e2e

import (
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// gcc numbers the statics inside C functions through the file (n.0, n.1).
// Adding one before them must not cost the others their values.
func TestRenumberedStatics(t *testing.T) {
	t.Parallel()
	a := start(t)
	extra := func(name string) string {
		return "int " + name + "(void) {\n\tstatic int m = 3, n = 4;\n\treturn m++ + n++;\n}\n"
	}
	said := a.edit("util.c", "int c_next(void) {", "int c_last(void);\n"+extra("c_first")+"int c_next(void) {",
		"return next_id * 1000 + n;", "return next_id * 1000 + n + 0 * c_first() + 0 * c_last();",
		"const char *c_name(void)", extra("c_last")+"const char *c_name(void)")
	a.patched(said, "c_next")
	st := a.next()
	if !strings.HasPrefix(st["c"], itoa(7000+st.num("tick"))+"/") {
		t.Errorf("c_next's n lost its value: c=%s at tick %d", st["c"], st.num("tick"))
	}
}

// A pointer to a function leads to its latest version, whether it is from before
// the first patch, from a new table, or from code that changed in the same save.
func TestPointers(t *testing.T) {
	t.Parallel()
	for name, options := range map[string][]string{
		"pic": {"-O0", "-fPIC"}, "pie": {"-O0", "-fPIE"}, "no pie": {"-O0", "-fno-pie", "-no-pie"}, "library": {"-O0", "-fPIC"},
		"optimised pic": {"-O2", "-fPIC"}, "optimised pie": {"-O2", "-fPIE"}, "optimised no pie": {"-O2", "-fno-pie", "-no-pie"}, "optimised library": {"-O2", "-fPIC"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "darwin" && strings.HasSuffix(name, "no pie") {
				t.Skip("macOS only runs such programs as arm64 if they are position-independent")
			}
			a := buildFiles(t, map[string]string{
				"point.c": `typedef int (*fn)(void);
int self(void), early(void);
static fn volatile kept, before;
int one(void) { return 5; }
int two(void) { fn volatile f = 0; return f ? f() : 0; }
int self(void) { kept = self; return 5; }
int again(void) { return kept ? kept() : self(); }
int early(void) { if (!before) before = one; return before(); }
fn table[] = {self, one};
int entry(int n) { fn volatile *t = table; return t[n](); }
`,
				"main.cpp": `#include <cstdio>
#include <unistd.h>
extern "C" int two(void), again(void), early(void), entry(int);
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d two=%d again=%d early=%d entry=%d\n", tick, two(), again(), early(), entry(1));
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return append([]string{"-g"}, options...) })
			if strings.HasSuffix(name, "library") {
				a.sh(env("CC", "cc"), "-shared", "-o", "libpoint.so", "point.c.o")
				a.sh(env("CXX", "c++"), "-o", "app", "main.cpp.o", a.dir+"/libpoint.so")
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "two", "0", "again", "5", "early", "5", "entry", "5")
			contains(t, a.edit("point.c", "one(void) { return 5;", "one(void) { return 6;", "= 0;", "= one;", "= self; return 5;", "= self; return 6;"), "✓ patched")
			a.next()
			a.want(a.next(), "two", "6", "again", "6", "early", "6", "entry", "6")
			contains(t, a.edit("point.c", "one(void) { return 6;", "one(void) { return 7;", "= self; return 6;", "= self; return 7;"), "✓ patched")
			a.want(a.next(), "two", "7", "again", "7", "early", "7", "entry", "7")
			contains(t, a.edit("point.c", "one(void) { return 7;", "one(void) { return 8;", "int two(void) {", "static const fn more[] = {self, one};\nint two(void) {", "f = one;", "f = more[early() > 0];"), "✓ patched")
			a.want(a.next(), "two", "8", "again", "7", "early", "8", "entry", "8")
			contains(t, a.edit("point.c", "one(void) { return 8;", "one(void) { return 9;", "= self; return 7;", "= self; return 8;"), "✓ patched")
			a.want(a.next(), "two", "9", "again", "8", "early", "9", "entry", "9")
		})
	}
}

// The entries of these tables are offsets, so what the object file says about
// them has their own places in it.
func TestRelativeTables(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "darwin" || runtime.GOARCH != "amd64" {
		t.Skip("the assembly is for Linux x86-64")
	}
	files := map[string]string{
		"rel.cpp": `struct Shape { virtual int zero() { return 0; } virtual int one() { return 5; } virtual int two() { return 5; } };
int sum(Shape *s) { return s->one() * 10 + s->two(); }
extern "C" int first() { return 5; }
extern "C" int second() { return 5; }
int made() { Shape s; return sum(&s); }
int offsets() { return 0; }
`,
		"main.cpp": `#include <cstdio>
#include <unistd.h>
int made(), offsets();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d made=%d offsets=%d\n", tick, made(), offsets());
		fflush(stdout);
		usleep(5000);
	}
}
`}
	a := buildFiles(t, files, func(string) []string {
		if clang(t) {
			return []string{"-g", "-O0", "-fno-rtti", "-fexperimental-relative-c++-abi-vtables"}
		}
		return []string{"-g", "-O0"}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "made", "55", "offsets", "0")
	contains(t, a.edit("rel.cpp", "one() { return 5;", "one() { return 6;", "two() { return 5;", "two() { return 6;",
		"int made() { Shape s;", "struct Round : Shape { int zero() override { return 1; } };\nint made() { Round s;",
		"first() { return 5;", "first() { return 6;", "second() { return 5;", "second() { return 6;",
		"int offsets() { return 0; }", `asm(".pushsection .rodata.offsets,\"a\"\noffsets_: .long first - .\n.long second - .\n.long first - offsets_\n.long second - offsets_\n.popsection");
extern "C" const int offsets_[4];
int offsets() {
	auto call = [](const void *base, int off) { return ((int (*)())((const char *)base + off))(); };
	return call(offsets_, offsets_[0]) * 1000 + call(offsets_ + 1, offsets_[1]) * 100 + call(offsets_, offsets_[2]) * 10 + call(offsets_, offsets_[3]);
}`), "✓ patched")
	a.want(a.next(), "made", "66", "offsets", "6666")
	contains(t, a.edit("rel.cpp", "one() { return 6;", "one() { return 7;", "two() { return 6;", "two() { return 7;",
		"first() { return 6;", "first() { return 7;", "second() { return 6;", "second() { return 7;"), "✓ patched")
	a.want(a.next(), "made", "77", "offsets", "7777")
}

// A file that hcc has no command for keeps the constants of a header.
func TestUnlisted(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"api.h": `#pragma once
#define STEP 7
#define SPARE 1
enum { SCALE = 3 };
inline int half(int n) { return n / 2; }
`,
		"prog.cpp":    "#include \"api.h\"\nint prog() { return STEP * 10 + SCALE + half(2) * 100; }\n",
		"strange.cpp": "#include \"api.h\"\nint strange() { return STEP * 10 + SCALE * SPARE; }\n",
		"other.cpp":   "int other() { return 1; }\n",
		"main.cpp": `#include <cstdio>
#include <unistd.h>
int prog(), strange(), other();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d prog=%d strange=%d other=%d\n", tick, prog(), strange(), other());
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.unlist("strange.cpp")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "prog", "173", "strange", "73")
	a.refused(a.edit("api.h", "STEP 7", "STEP 8"), "strange.cpp uses api.h too, and isn't in compile_commands.json")
	a.want(a.next(), "prog", "173", "strange", "73")
	contains(t, a.edit("other.cpp", "return 1", "return 2"), "✓ patched")
	contains(t, a.edit("api.h", "STEP 8", "STEP 7"), "no function changed")
	contains(t, a.edit("api.h", "SPARE 1", "SPARE 2"), "· strange.cpp uses api.h too, but isn't in compile_commands.json")
	contains(t, a.edit("api.h", "n / 2", "n / 2 + 1"), "✓ patched half(int)", "strange.cpp uses api.h too, but isn't in compile_commands.json")
	a.want(a.next(), "prog", "273", "strange", "73", "other", "2")
	contains(t, a.edit("prog.cpp", "SCALE +", "SCALE + 1 +"), "✓ patched prog()")
	a.want(a.next(), "prog", "274", "strange", "73")
}

// __FILE__ is the name that the build gave the compiler, also in new code.
func TestFileNames(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"where.h": "inline const char *header() { return __FILE__; }\n",
		"where.cpp": `#include "where.h"
const char *own() { return __FILE__; }
const char *other() { return header(); }
`,
		"main.cpp": `#include <cstdio>
#include <unistd.h>
const char *own(), *other();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d own=%s other=%s\n", tick, own(), other());
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start("all", nil)
	st := a.next()
	a.want(st, "own", "where.cpp")
	a.poll("the faster compile", func() bool {
		return slices.ContainsFunc(a.snapshot(&a.fast), func(l string) bool { return strings.Contains(l, " where.cpp are faster now") })
	})
	contains(t, a.edit("where.cpp", "own() { return", "own() { static int calls; calls++; return", "return header();", "static int calls; calls++; return header();"), "✓ patched", "with precompiled headers")
	contains(t, a.edit("where.h", "{ return", "{ static int calls; calls++; return"), "✓ patched")
	a.want(a.next(), "own", st["own"], "other", st["other"])
}

// Patches see the compiler's macros as the build has them, in each way that
// hotcraft compiles, and inline assembly that depends on them fits.
func TestCompilerMacros(t *testing.T) {
	t.Parallel()
	const header = `#ifndef SEE_H
#define SEE_H
#ifdef __PIC__
#define PIC __PIC__
#else
#define PIC 0
#endif
#ifdef __PIE__
#define PIE __PIE__
#else
#define PIE 0
#endif
static inline int from_header(void) { return 100 + PIC * 10 + PIE; }
#endif
`
	const how = `
int shared = 7;
static int *reach(void) {
	int *p = &shared;
#if defined(__x86_64__) && defined(__linux__)
#if PIE
	__asm__("leaq shared(%%rip), %0" : "=r"(p));
#elif PIC
	__asm__("movq shared@GOTPCREL(%%rip), %0" : "=r"(p));
#else
	__asm__("movl $shared, %k0" : "=r"(p));
#endif
#endif
	return p;
}
`
	for name, options := range map[string][]string{
		"default": nil, "pie": {"-fpie", "-pie"}, "PIE": {"-fPIE", "-pie"}, "no pie": {"-fno-pie", "-no-pie"}, "library": {"-fPIC"}, "small library": {"-fpic"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "darwin" && name == "no pie" {
				t.Skip("macOS only runs such programs as arm64 if they are position-independent")
			}
			a := buildFiles(t, map[string]string{
				"see.h":     header,
				"in_c.c":    "#include \"see.h\"\n" + strings.ReplaceAll(how, "shared", "shared_c") + "int in_c(void) { return PIC * 10 + PIE; }\nint head_c(void) { return from_header(); }\nint asm_c(void) { return *reach(); }\n",
				"in_cc.cpp": "#include \"see.h\"\nextern \"C\" {" + how + "}\nint in_cc() { return PIC * 10 + PIE; }\nint head_cc() { return from_header(); }\nint asm_cc() { return *reach(); }\n",
				"before.c":  "int before(void) { return PIC * 10 + PIE; }\n",
				"main.cpp": `#include <cstdio>
#include <unistd.h>
extern "C" int in_c(void), head_c(void), asm_c(void), before(void);
int in_cc(), head_cc(), asm_cc();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d c=%d cc=%d head=%d/%d asm=%d/%d before=%d\n", tick, in_c(), in_cc(), head_c(), head_cc(), asm_c(), asm_cc(), before());
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(file string) []string {
				if file == "before.c" {
					return append([]string{"-g", "-O0", "-include", "see.h"}, options...)
				}
				return append([]string{"-g", "-O0"}, options...)
			})
			cc := env("CC", "cc")
			made := []string{"-include", "see.h"}
			if strings.Contains(cc, "clang") || runtime.GOOS == "darwin" {
				a.sh(append([]string{cc, "-g", "-O0", "-x", "c-header", "see.h", "-o", "see.h.pch"}, options...)...)
				made = []string{"-Xclang", "-include-pch", "-Xclang", "see.h.pch", "-Xclang", "-include", "-Xclang", "see.h"}
			} else {
				a.sh(append([]string{cc, "-g", "-O0", "-x", "c-header", "see.h", "-o", "see.h.gch"}, options...)...)
			}
			a.commands(func(db []command) []command {
				for i, c := range db {
					if at := slices.Index(c.Arguments, "-include"); at > 0 {
						db[i].Arguments = slices.Concat(c.Arguments[:at], made, c.Arguments[at+2:])
						a.sh(db[i].Arguments...)
					}
				}
				return db
			})
			parts := []string{"in_c.c.o", "in_cc.cpp.o", "before.c.o"}
			if strings.HasSuffix(name, "library") {
				a.sh(append([]string{env("CXX", "c++"), "-shared", "-o", "libsee.so"}, parts...)...)
				parts = []string{a.dir + "/libsee.so"}
			}
			a.sh(slices.Concat([]string{env("CXX", "c++"), "-o", "app", "main.cpp.o"}, parts, options)...)
			a.start("all", nil)
			st := a.next()
			n := st.num("c")
			if st.num("before") != n || st.num("cc") != n {
				t.Fatalf("the build has %v", st)
			}
			check := func(step int) {
				t.Helper()
				v := itoa(n + step*1000)
				h := itoa(100 + n + step*1000)
				a.want(a.next(), "c", v, "cc", v, "before", v, "head", h+"/"+h, "asm", itoa(7+step*1000)+"/"+itoa(7+step*1000))
			}
			a.poll("the faster compiles", func() bool {
				n := 0
				for _, l := range a.snapshot(&a.fast) {
					if strings.Contains(l, "in_c") && strings.Contains(l, " are faster now") {
						n++
					}
				}
				return n == 2
			})
			for step, was := 1, ""; step <= 2; step++ {
				now := itoa(step*1000) + " + "
				for _, f := range []string{"in_c.c", "in_cc.cpp"} {
					said := a.edit(f, "return "+was+"PIC", "return "+now+"PIC", "return "+was+"*reach", "return "+now+"*reach")
					contains(t, said, "✓ patched")
					if step == 1 {
						contains(t, said, "with precompiled headers")
					}
				}
				contains(t, a.edit("before.c", "return "+was+"PIC", "return "+now+"PIC"), "✓ patched")
				contains(t, a.edit("see.h", "return "+was+"100", "return "+now+"100"), "✓ patched")
				check(step)
				was = now
			}
		})
	}
}

// A compiler that doesn't say which macros it has.
func TestUnknownMacros(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"how.cpp":   "int how() {\n#ifdef __PIE__\n\treturn 10;\n#else\n\treturn 20;\n#endif\n}\n",
		"plain.cpp": "int plain() { return 1; }\n",
		"main.cpp": `#include <cstdio>
#include <unistd.h>
int how(), plain();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d how=%d plain=%d\n", tick, how(), plain());
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.write("quiet.sh", "#!/bin/sh\ncase \"$*\" in *-dM*) exit 1;; esac\nexec \"$@\"\n")
	os.Chmod(a.dir+"/quiet.sh", 0o755)
	a.commands(func(db []command) []command {
		for i := range db {
			db[i].Arguments = append([]string{a.dir + "/quiet.sh"}, db[i].Arguments...)
		}
		return db
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	st := a.next()
	contains(t, a.edit("plain.cpp", "return 1;", "return 2;"), "✓ patched plain()")
	a.refused(a.edit("how.cpp", "10;", "11;", "20;", "21;"), "how.cpp uses __PIE__, which hcc can't make the same as in the build")
	a.want(a.next(), "how", st["how"], "plain", "2")
}

// Lambdas are numbered within their function. An existing std::function
// must never end up running another lambda's body.
func TestLambdas(t *testing.T) {
	t.Parallel()
	a := start(t)
	a.want(a.next(), "callback", "606")
	a.patched(a.edit("main.cpp", "return base + x;", "return base + x * 2;"), "operator()(int) const", "*")
	a.want(a.next(), "callback", "612")
	a.patched(a.edit("main.cpp", "// LAMBDAS", "auto first = [](int x) { return x - 1; };\n\tbase = first(base);"), "make_callback(int)", "*")
	a.want(a.next(), "callback", "612")
	a.edit("main.cpp", "auto first = [](int x) { return x - 1; };\n\tbase = first(base);", "// LAMBDAS")
	said := a.edit("main.cpp", "return [base](int x) { return base + x * 2; };", "long more = 5;\n\treturn [more, base](int x) { return base + x + (int)more; };")
	if !strings.Contains(said, "not patched") || !strings.Contains(said, "lambda") {
		t.Errorf("a lambda with other captures: %s", said)
	}
	a.want(a.next(), "callback", "612")
}

// A thread that blocks every signal can't be paused with one. hotcraft only
// uses signals where it can't use ptrace.
func TestDeafThread(t *testing.T) {
	t.Setenv("DEAF", "1")
	a := start(t)
	said := a.edit("main.cpp", `"v1"`, `"v2"`)
	if a.signals() {
		if !strings.Contains(said, "blocks signals") {
			t.Errorf("not refused: %s", said)
		}
		a.want(a.next(), "label", "v1")
		if said = a.edit("main.cpp", `"v2"`, `"v3"`); !strings.Contains(said, "blocks signals") {
			t.Errorf("the second time: %s", said)
		}
		a.want(a.next(), "label", "v1")
		return
	}
	a.patched(said, "label()")
	a.want(a.next(), "label", "v2")
}

// A variable that was taken out of the source is still in the program, and
// comes back with the memory it had.
func TestComesBack(t *testing.T) {
	t.Parallel()
	a := start(t)
	const was, now = "static int counter = 90;", "static char counter[100000];"
	a.patched(a.edit("util.c", was, "", "\tcounter++;\n", ""), "c_next")
	said := a.edit("util.c", "int c_next(void) {", now+"\nint c_next(void) {", "n++;", "n++;\n\tcounter[99999]++;")
	if !strings.Contains(said, "the type of counter changed") {
		t.Errorf("not refused: %s", said)
	}
	a.patched(a.edit("util.c", now, was, "\tcounter[99999]++;", "\tn += 100 * (counter > 90);"), "c_next")
	a.poll("counter to have its old value", func() bool {
		n, _, _ := strings.Cut(a.next()["c"], "/")
		return len(n) > 4
	})
}

// gcc calls a nested function through a pointer to code that it writes to the
// stack. Programs without such a function can't run code there.
func TestNestedFunction(t *testing.T) {
	t.Parallel()
	if strings.Contains(env("CC", "cc"), "clang") || runtime.GOOS == "darwin" {
		t.Skip("only gcc has nested functions")
	}
	a := start(t)
	said := a.edit("util.c", "int c_next(void) {\n\tstatic int n = 0;\n\tn++;", "int call(void (*f)(void)) { f(); return 0; }\nint c_next(void) {\n\tstatic int n = 0;\n\tint by = 1;\n\tvoid add(void) { n += by; }\n\tcall(add);")
	if !strings.Contains(said, "nested function") {
		t.Errorf("not refused: %s", said)
	}
	a.next()

	b := buildFiles(t, map[string]string{
		"pick.c": `int run(int n) {
	__label__ one, two;
	void *pick(int n) { return n == 1 ? &&one : &&two; }
	goto *pick(n);
one:
	return 1;
two:
	return 2;
}
int leave(int n) {
	__label__ out;
	int r = 1;
	void inner(void) { if (n > 1) goto out; }
	inner();
	r = 3;
out:
	return r * 10;
}
`,
		"main.cpp": `#include <cstdio>
#include <unistd.h>
extern "C" int run(int), leave(int);
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d run=%d leave=%d\n", tick, run(2), leave(2));
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	b.start(os.Getenv("HOTCRAFT_FAST"), nil)
	b.want(b.next(), "run", "2", "leave", "10")
	b.refused(b.edit("pick.c", "return 2;", "return 5;"), "goes to a label of run, which is in its old code")
	b.want(b.next(), "run", "2")
	b.edit("pick.c", "return 5;", "return 2;")
	b.refused(b.edit("pick.c", "r * 10", "r * 20"), "goes to a label of leave, which is in its old code")
	b.want(b.next(), "leave", "10")
	b.patched(b.edit("pick.c", "r * 20", "r * 10", "n == 1", "n == 2"), "pick.0")
	b.want(b.next(), "run", "1", "leave", "10")
}
