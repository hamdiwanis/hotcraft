package e2e

import (
	"os"
	"strings"
	"testing"
)

const (
	valuesHeader = `#pragma once
extern int made;
struct V { long n; V(long n) : n(n) { ++made; } ~V() { n = 0; } };
long one(); long two();
template<class T> long shaped(T by) { static long n = 500; return n += by; }
struct Counter { long up(int by) { static long n = 600; return n += by; } };
`
	valuesMain = `#include "values.h"
#include <stdio.h>
#include <unistd.h>
int made;
static long hits(int by) { static long n = 100; n += by; return n; }
long whole(int by) { static V v(200); return v.n += by; }
long own(int by) { static thread_local V v(300); return v.n += by; }
struct Member { long up(int by); };
long Member::up(int by) { static long n = 400; return n += by; }
void show(long tick) {
	long header = Counter().up(1);
	printf("tick=%ld hits=%ld whole=%ld own=%ld member=%ld shaped=%ld header=%ld one=%ld two=%ld made=%d\n", tick, hits(1) - tick, whole(1) - tick, own(1) - tick,
		Member().up(1) - tick, shaped(1) - tick, header - tick, one() - tick, two() - tick, made);
	fflush(stdout);
}
int main() { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }
`
	valuesOne   = "#include \"values.h\"\nstatic long n = 700;\nstatic V none(0);\nlong one() { return ++n + none.n; }\n"
	valuesTwo   = "#include \"values.h\"\nlong two() { return Counter().up(0) + 200; }\n"
	valuesThere = "#include \"values.h\"\nlong n = 700;\nstatic V none(0);\nlong two() { return Counter().up(0) + 200 + none.n; }\n"
)

func startValues(t *testing.T, optimise string) *app {
	t.Helper()
	a := buildFiles(t, map[string]string{"main.cpp": valuesMain, "one.cpp": valuesOne, "two.cpp": valuesTwo, "values.h": valuesHeader}, func(string) []string { return []string{"-g", optimise} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.holds()
	return a
}

// holds checks that no variable has begun again.
func (a *app) holds() {
	a.t.Helper()
	a.want(a.next(), "hits", "100", "whole", "200", "own", "300", "member", "400", "shaped", "500", "header", "600", "one", "700", "two", "800", "made", "3")
}

// A function with other parameters keeps its static variables, and so does the
// old one when the edit is undone.
func TestValuesOfParameters(t *testing.T) {
	t.Parallel()
	a := startValues(t, "-O0")
	for _, c := range [][]string{
		{"static long hits(int by)", "static long hits(int by, int)", "hits(1)", "hits(1, 0)"},
		{"long whole(int by)", "long whole(int by, int)", "whole(1)", "whole(1, 0)"},
		{"long own(int by)", "long own(int by, int)", "own(1)", "own(1, 0)"},
		{"long up(int by); }", "long up(int by) const; }", "Member::up(int by)", "Member::up(int by) const"},
	} {
		said := a.edit("main.cpp", c...)
		if a.blind(said) {
			a.holds()
			return
		}
		a.patched(said, "show(long)", "*")
		a.holds()
		var back []string
		for i := 0; i < len(c); i += 2 {
			back = append(back, c[i+1], c[i])
		}
		a.patched(a.edit("main.cpp", back...), "show(long)", "*")
		a.holds()
	}
	const why = "its value would be lost"
	contains(t, a.edit("main.cpp", "static long hits(int by) { static long n = 100; n += by; return n; }", "namespace ns { long hits(int by) { static long n = 100; n += by; return n; } }", " hits(1)", " ns::hits(1)"), "not patched", why)
	a.holds()
}

func TestValuesInHeader(t *testing.T) {
	t.Parallel()
	a := startValues(t, "-O0")
	files := map[string]string{"values.h": a.read("values.h", "shaped(T by)", "shaped(T by, int)", "up(int by)", "up(int by, int)"),
		"main.cpp": a.read("main.cpp", "shaped(1)", "shaped(1, 0)", "Counter().up(1)", "Counter().up(1, 0)"), "two.cpp": a.read("two.cpp", "up(0)", "up(0, 0)")}
	back := map[string]string{"values.h": a.read("values.h"), "main.cpp": a.read("main.cpp"), "two.cpp": a.read("two.cpp")}
	said := a.both(files)
	if a.blind(said) {
		a.holds()
		return
	}
	a.patched(said, "show(long)", "*")
	a.holds()
	a.patched(a.both(back), "show(long)", "*")
	a.holds()
}

// Variables go to another file, without a function that uses them.
func TestValuesOfOtherFile(t *testing.T) {
	t.Parallel()
	a := startValues(t, "-O0")
	was := map[string]string{"one.cpp": a.read("one.cpp"), "two.cpp": a.read("two.cpp")}
	files := map[string]string{"one.cpp": a.read("one.cpp", "static long n = 700;\nstatic V none(0);", "extern long n;", "++n + none.n", "n += 1"), "two.cpp": valuesThere}
	said := a.both(files)
	a.patched(said, "one()", "*")
	contains(t, said, "two.cpp has functions or variables that were in one.cpp")
	a.holds()
	a.patched(a.both(was), "one()", "*")
	a.holds()
}

// The compiler may keep an optimised file's variable in another form.
func TestValuesOptimised(t *testing.T) {
	t.Parallel()
	a := startValues(t, "-O2")
	contains(t, a.both(map[string]string{"one.cpp": a.read("one.cpp", "static long n = 700;\nstatic V none(0);", "extern long n;", "++n + none.n", "n += 1"), "two.cpp": valuesThere}), "not patched", "is optimised")
	a.holds()
	a.both(map[string]string{"one.cpp": valuesOne, "two.cpp": valuesTwo})
	contains(t, a.edit("main.cpp", "static long hits(int by)", "static long hits(int by, int)", "hits(1)", "hits(1, 0)"), "not patched", "its value would be lost")
	a.holds()
}

// What is static in a function that comes back must not be what another one took
// over meanwhile.
func TestValuesComeBack(t *testing.T) {
	t.Parallel()
	const (
		main  = "#include <stdio.h>\n#include <unistd.h>\n"
		loop  = "int main() { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
		one   = "long hits(int by) { static long n = 100; return n += by; }\n"
		two   = "long hits(int by, int) { static long n = 100; return n += by; }\n"
		calls = "void show(long tick) { printf(\"tick=%ld hits=%ld second=%ld\\n\", tick, CALLS); fflush(stdout); }\n"
		n     = "static long n = 100;\n"
		table = n + "static long *const at[] = {&n};\n"
		there = n + "long fb() { return ++n; }\n"
		none  = "long other() { return 1; }\n"
		decl  = main + "long fa(); long fb();\n"
	)
	show := func(text string) string { return strings.Replace(calls, "CALLS", text, 1) + loop }
	for _, c := range []struct {
		name   string
		saves  [3]map[string]string
		second string // how much the function that is back counts for itself
	}{
		{"parameters", [3]map[string]string{
			{"main.cpp": main + one + show("hits(1) - tick, 0L")},
			{"main.cpp": main + two + show("hits(1, 0) - tick, 0L")},
			{"main.cpp": main + two + one + show("hits(1, 0) - tick, hits(0)")},
		}, "100"},
		{"file", [3]map[string]string{
			{"main.cpp": decl + show("fa() - tick, 0L"), "a.cpp": n + "long fa() { return ++n; }\n" + none, "b.cpp": "long fb() { return 1; }\n"},
			{"main.cpp": decl + show("fb() - tick, 0L"), "a.cpp": none, "b.cpp": there},
			{"main.cpp": decl + show("fb() - tick, fa() - fa() + 1"), "a.cpp": n + "long fa() { return ++n; }\n" + none},
		}, "0"},
		{"pointer", [3]map[string]string{
			{"main.cpp": decl + show("fa() - tick, 0L"), "a.cpp": table + "long fa() { return ++*at[0]; }\n" + none, "b.cpp": "long fb() { return 1; }\n"},
			{"main.cpp": decl + show("fb() - tick, 0L"), "a.cpp": none, "b.cpp": there},
			{"main.cpp": decl + show("fb() - tick, fa() - fa() + 1"), "a.cpp": table + "long fa() { return ++*at[0]; }\n" + none},
		}, "0"},
	} {
		for _, again := range []bool{false, true} {
			t.Run(c.name+map[bool]string{true: " after a restart"}[again], func(t *testing.T) {
				t.Parallel()
				a := buildFiles(t, c.saves[0], func(string) []string { return []string{"-g", "-O0"} })
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				a.want(a.next(), "hits", "100")
				said := a.both(c.saves[1])
				if a.blind(said) {
					a.want(a.next(), "hits", "100")
					return
				}
				a.want(a.next(), "hits", "100")
				if again {
					a.restart()
					a.want(a.next(), "hits", "100")
				}
				a.patched(a.both(c.saves[2]), "*")
				for range 3 {
					a.want(a.next(), "hits", "100", "second", c.second)
				}
			})
		}
	}
}

// A variable in another file, and out of its namespace too, may be the same one.
func TestValuesOutOfNamespace(t *testing.T) {
	t.Parallel()
	const main = "#include <stdio.h>\n#include <unistd.h>\nlong f(); long other();\nint main() { for (long tick = 1;; tick++) { printf(\"tick=%ld f=%ld other=%ld\\n\", tick, f() - tick, other()); fflush(stdout); usleep(20000); } }\n"
	a := buildFiles(t, map[string]string{"main.cpp": main, "a.cpp": "namespace app { long n = 1000; }\nlong f() { return ++app::n; }\n", "b.cpp": "long other() { return 1; }\n"}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.refused(a.both(map[string]string{"a.cpp": "extern long n;\nlong f() { return ++n; }\n", "b.cpp": "long n = 1000;\nlong other() { return 1; }\n"}), "its value would be lost")
	a.want(a.next(), "f", "1000")
}

// Lambdas with the same code are told apart by where they are.
func TestValuesOfLambdas(t *testing.T) {
	t.Parallel()
	const (
		one  = "\tauto one = [] { static long n = 1000; return ++n; };\n"
		two  = "\tauto two = [] { static long n = 5000000; return ++n; };\n"
		main = "#include <stdio.h>\n#include <unistd.h>\nvoid show(long tick) {\n" + one + two + "\tprintf(\"tick=%ld one=%ld two=%ld\\n\", tick, one() - tick, two() - tick);\n\tfflush(stdout);\n}\n" +
			"int main() { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
	)
	a := buildFiles(t, map[string]string{"main.cpp": main}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "one", "1000", "two", "5000000")
	if a.blind(a.edit("main.cpp", one+two, two+one)) {
		return
	}
	a.want(a.next(), "one", "1000", "two", "5000000")
	a.patched(a.edit("main.cpp", two+one, "\ttick += 0;\n"+one+two), "*")
	a.want(a.next(), "one", "1000", "two", "5000000")
	a.refused(a.edit("main.cpp", "n = 1000;", "n = 5000000;", "auto two = [] { static long n = 5000000", "auto two = [] { static long n = 1000"), "can't tell them apart")
	a.want(a.next(), "one", "1000", "two", "5000000")
}

// Compilers number classes of one name too.
func TestValuesOfLocalClasses(t *testing.T) {
	t.Parallel()
	const (
		one  = "\t{ struct S { long up() { static long n = 1000; return ++n; } } s; one = s.up(); }\n"
		two  = "\t{ struct S { long up() { static long n = 5000000; return ++n; } } s; two = s.up(); }\n"
		main = "#include <stdio.h>\n#include <unistd.h>\nvoid show(long tick) {\n\tlong one, two;\n" + one + two + "\tprintf(\"tick=%ld one=%ld two=%ld\\n\", tick, one - tick, two - tick);\n\tfflush(stdout);\n}\n" +
			"int main() { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
	)
	a := buildFiles(t, map[string]string{"main.cpp": main}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.refused(a.edit("main.cpp", one+two, two+one), "there are several show::S, and it isn't clear which is which now")
	a.want(a.next(), "one", "1000", "two", "5000000")
	a.edit("main.cpp", two+one, one+two)
	if a.blind(a.edit("main.cpp", "one = s.up();", "one = s.up() + 7;")) {
		return
	}
	a.want(a.next(), "one", "1007", "two", "5000000")
}

// Any new string of the file moves the compiler's numbers.
func TestSameNameOptimised(t *testing.T) {
	const (
		one    = "{ static long n = 1; n += step; r += n; }"
		two    = "{ static long n = 1000; long *p = &n; *p += step; keep(p); r += *p * 100000; }"
		pair   = "{ static struct { long a, b; } p; p.a += step; p.b += p.a; r += p.a * 0; }"
		again  = "{ static struct { long a, b; } p; p.b += step; p.a += p.b; r += p.b * 0; }"
		body   = "{ long r = 0; " + one + " " + two + " " + pair + " " + again + " return r; }\n"
		show   = "__attribute__((noinline)) void show(long tick) { long r = count(tick); printf(\"tick=%ld one=%ld two=%ld\\n\", tick, r % 100000 - tick, r / 100000 - tick); fflush(stdout); }\n"
		head   = "#include <stdio.h>\n#include <unistd.h>\nstatic volatile long step = 1;\n__attribute__((noinline)) void keep(long *p) { __asm__ volatile(\"\" : : \"r\"(p) : \"memory\"); }\n"
		loop   = "int main(void) { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
		before = "void show(long tick) { "
	)
	t.Parallel()
	for name, c := range map[string][2]string{
		"inlined":  {"main.c", "static inline long count(long k) " + body},
		"copy":     {"main.c", "long count(long k) " + body},
		"template": {"main.cpp", "template <class T> static T counted(T k) " + body + "static long count(long k) { return counted<long>(k); }\n"},
		"lambda":   {"main.cpp", "static long count(long k) { auto in = [&] " + strings.TrimSpace(body) + "; return in(); }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{c[0]: head + c[1] + show + loop}, func(string) []string { return []string{"-g", "-O2"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "one", "1", "two", "1000")
			a.patched(a.edit(c[0], before, before+"puts(\"new\"); "), "*")
			a.want(a.next(), "one", "1", "two", "1000")
			a.patched(a.edit(c[0], before+"puts(\"new\"); ", before), "*")
			a.want(a.next(), "one", "1", "two", "1000")
			contains(t, a.edit(c[0], one, ""), "not patched", "there are several static variables like")
			a.want(a.next(), "one", "1", "two", "1000")
		})
	}
}

// Compilers only number static variables of the same name.
func TestValuesInBlocks(t *testing.T) {
	const (
		ten    = "static long n = 10;\n\t\tr = ++n;"
		twenty = "static long n = 20;\n\t\tr = ++n * 1000;"
		blocks = "\tif (k) {\n\t\t" + ten + "\n\t} else {\n\t\t" + twenty + "\n\t}\n"
		main   = "#include <stdio.h>\n#include <unistd.h>\nlong f(int k) {\n\tlong r;\n" + blocks + "\treturn r;\n}\n__attribute__((noinline)) void show(long tick) { printf(\"tick=%ld one=%ld two=%ld\\n\", tick, f(1) - tick, f(0) - tick * 1000); fflush(stdout); }\n" +
			"int main(void) { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
	)
	t.Parallel()
	for _, c := range [][2]string{{"main.c", "-O0"}, {"main.c", "-O2"}, {"main.cpp", "-O0"}, {"main.cpp", "-O2"}} {
		t.Run(c[0]+c[1], func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{c[0]: main}, func(string) []string { return []string{"-g", c[1]} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "one", "10", "two", "20000")
			turned := "\tif (!k) {\n\t\t" + twenty + "\n\t} else {\n\t\t" + ten + "\n\t}\n"
			contains(t, a.edit(c[0], blocks, turned), "not patched", "it isn't clear which is which now")
			a.want(a.next(), "one", "10", "two", "20000")
			a.edit(c[0], turned, blocks)
			a.patched(a.edit(c[0], "r = ++n;", "r = ++n + 5;"), "*")
			a.want(a.next(), "one", "15", "two", "20000")
			a.patched(a.edit(c[0], "r = ++n + 5;", "r = ++n + 7;", "* 1000;", "* 1000 + 1;"), "*")
			a.want(a.next(), "one", "17", "two", "20001")
		})
	}
}

// If the text of the blocks can't be compared, only a function that stays as it is
// goes in.
func TestValuesInOtherBlocks(t *testing.T) {
	const (
		inc    = "static long n = 3;\nif (k > 1) return n;\n"
		before = "long a(int k) {\n\tif (k) {\n#include \"part.inc\"\n\t}\n\t{ static long n = 5; return n; }\n}\n"
		within = "\tif (k == 5) {\n#include \"part.inc\"\n\t}\n"
		one    = " {\n\t\tstatic long n;\n\t\treturn n += 1;\n\t}"
		two    = " {\n\t\tstatic long n;\n\t\treturn n += 1000;\n\t}"
		is     = "\tif (k)" + one + " else" + two + "\n"
		turned = "\tif (!k)" + two + " else" + one + "\n"
		head   = "#include <stdio.h>\n#include <unistd.h>\n"
		show   = "__attribute__((noinline)) void show(long tick) { printf(\"tick=%ld ones=%ld thousands=%ld\\n\", tick, f(1) - tick, f(0) - tick * 1000); fflush(stdout); }\n" +
			"int main(void) { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
		f = "__attribute__((noinline)) long f(int k) {\n"
	)
	t.Parallel()
	for name, text := range map[string]string{
		"other function": head + before + f + is + "}\n" + show,
		"the function":   head + f + within + is + "}\n" + show,
		"no file":        head + "#line 100 \"gone.y\"\n" + f + is + "}\n" + show,
	} {
		for _, file := range []string{"main.c", "main.cpp"} {
			t.Run(name+" "+file, func(t *testing.T) {
				t.Parallel()
				a := buildFiles(t, map[string]string{file: text, "part.inc": inc}, func(string) []string { return []string{"-g", "-O0"} })
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				a.want(a.next(), "ones", "0", "thousands", "0")
				a.refused(a.edit(file, is, turned), "it isn't clear which is which now")
				a.want(a.next(), "ones", "0", "thousands", "0")
				a.edit(file, turned, is)
				a.patched(a.edit(file, "f(1) - tick", "f(1) - tick + 7"), "show", "*")
				a.want(a.next(), "ones", "7", "thousands", "0")
			})
		}
	}
}

// Edits as people make them go in although a function has includes, macros or
// another line number, and in a file that includes others.
func TestOrdinaryEditsOfStatics(t *testing.T) {
	t.Parallel()
	const (
		head = "#include <stdio.h>\n#include <unistd.h>\n#include \"once.h\"\n"
		once = "#define ONCE(x) do { static long done; if (!done++) made += x; } while (0)\nextern long made;\n"
		show = "long made;\n__attribute__((noinline)) void show(long tick) { long got = f(tick & 1); printf(\"tick=%ld got=%ld made=%ld\\n\", tick, got - tick, made); fflush(stdout); }\n" +
			"int main(void) { for (long tick = 1;; tick++) { show(tick); usleep(20000); } }\n"
		macros = "__attribute__((noinline)) long f(int k) {\n\tstatic long n = 100;\n\tONCE(1);\n\tif (k) ONCE(2); else ONCE(3);\n\tn++;\n\tONCE(4);\n\treturn n;\n}\n"
		part   = "__attribute__((noinline)) long f(int k) {\n\tstatic long n = 100;\n\tif (k == 7) {\n#include \"part.inc\"\n\t}\n\tn++;\n\treturn n;\n}\n"
		lines  = "#line 7 \"gone.y\"\n__attribute__((noinline)) long f(int k) {\n\tstatic long n = 100;\n\tn++;\n\treturn n;\n}\n#line 90 \"main.c\"\n"
		blocks = "__attribute__((noinline)) long f(int k) {\n\tif (k > 1) {\n\t\tstatic long n = 7;\n\t\treturn n;\n\t}\n\tstatic long n = 100;\n\tn++;\n\treturn n;\n}\n"
	)
	for name, files := range map[string]map[string]string{
		"macros":    {"main.c": head + macros + show},
		"include":   {"main.c": head + part + show, "part.inc": "static long m = 3;\nif (k > 1) return m;\n"},
		"generated": {"main.c": head + lines + show},
		"unity":     {"main.c": head + "#include \"f.inc\"\n#include \"g.inc\"\n" + show, "f.inc": blocks, "g.inc": "long g(int k) { if (k) { static long n = 1; return n; } static long n = 2; return n; }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files["once.h"] = once
			a := buildFiles(t, files, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "got", "100")
			file := "main.c"
			if name == "unity" {
				file = "f.inc"
			}
			made := a.next()["made"]
			a.patched(a.edit(file, "\tn++;\n", "\tn += 1;\n\tif (k > 5) n = 0;\n"), "f", "*")
			a.want(a.next(), "got", "100", "made", made)
			a.patched(a.edit(file, "return n;\n}\n", "return n + 5;\n}\n"), "f", "*")
			a.want(a.next(), "got", "105", "made", made)
			a.patched(a.edit("main.c", "got - tick, made", "got - tick + 1, made"), "show", "*")
			a.want(a.next(), "got", "106", "made", made)
		})
	}
}
