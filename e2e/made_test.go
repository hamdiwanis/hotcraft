package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const madeMain = `#include <stdio.h>
#include <unistd.h>
extern "C" void show(long);
int main() { setvbuf(stdout, 0, _IOLBF, 0); for (long tick = 1;; tick++) { printf("tick=%ld ", tick); show(tick); usleep(20000); } }
`

const madeMacros = `#include <stdio.h>
#define CAT_(a, b) a##b
#define CAT(a, b) CAT_(a, b)
`

// eachMade runs a test for C and C++, with and without optimisation.
func eachMade(t *testing.T, files map[string]string, test func(t *testing.T, a *app, file string)) {
	for _, ext := range []string{".c", ".cpp"} {
		for _, o := range []string{"-O0", "-O2"} {
			t.Run(ext[1:]+o, func(t *testing.T) {
				t.Parallel()
				all := map[string]string{"main.cpp": madeMain}
				for n, text := range files {
					if strings.HasSuffix(n, ".c") {
						if n = strings.TrimSuffix(n, ".c") + ext; ext == ".cpp" {
							text = strings.Replace(text, "void show(long", `extern "C" void show(long`, 1)
						}
					}
					all[n] = text
				}
				a := buildFiles(t, all, func(string) []string { return []string{"-g", o} })
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				test(t, a, "a"+ext)
			})
		}
	}
}

func (a *app) keeps(said string, pairs ...string) {
	a.t.Helper()
	if !strings.HasPrefix(said, "hcc ✓ patched") && !strings.Contains(said, "no function changed") {
		a.t.Fatal(said)
	}
	a.want(a.next(), pairs...)
}

// A count is the number of ticks, so what show prints stays 0 while each
// variable keeps its value and goes on with its own.
func TestVariablesNamedByLine(t *testing.T) {
	t.Parallel()
	for name, number := range map[string]string{"line": "__LINE__", "counter": "__COUNTER__"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachMade(t, map[string]string{"a.c": madeMacros + `#define COUNT(slot, by) COUNT_(slot, by, CAT(hits_, ` + number + `))
#define COUNT_(slot, by, name) static long name; slot = name += (by);
static int steps(void) { return 1; }
void show(long t) {
	long ones, thousands, more = 0;
	COUNT(ones, 1)
	COUNT(thousands, 1000)
	printf("ones=%ld thousands=%ld more=%ld v=%d\n", ones - t, thousands / 1000 - t, more, 0);
}
`}, func(t *testing.T, a *app, file string) {
				a.want(a.next(), "ones", "0", "thousands", "0")
				a.keeps(a.edit(file, "static int steps", "// one\nstatic int steps", "more, 0)", "more, 1)"), "ones", "0", "thousands", "0", "v", "1")
				a.keeps(a.edit(file, "// one\n", "// one\n// two\n// three\n", "more, 1)", "more, 2)"), "ones", "0", "thousands", "0", "v", "2")
				a.keeps(a.edit(file, "\tCOUNT(ones, 1)\n\tCOUNT(thousands, 1000)\n", "\tCOUNT(thousands, 1000)\n\tCOUNT(ones, 1)\n", "more, 2)", "more, 3)"), "ones", "0", "thousands", "0", "v", "3")
				a.keeps(a.edit(file, "// two\n", "", "\tCOUNT(thousands, 1000)\n\tCOUNT(ones, 1)\n", "\tCOUNT(ones, 1)\n\tCOUNT(thousands, 1000)\n", "more, 3)", "more, 4)"), "ones", "0", "thousands", "0", "v", "4")
				a.keeps(a.edit(file, "\tCOUNT(ones, 1)\n", "\tCOUNT(more, 1000000)\n\tCOUNT(ones, 1)\n", "more, 4)", "more / 1000000 < t, 5)"), "ones", "0", "thousands", "0", "more", "1", "v", "5")
				a.keeps(a.edit(file, "(ones, 1)", "(ones, 1 * (t > 0))", "(thousands, 1000)", "(thousands, 1000 * (t > 0))", "t, 5)", "t, 6)"), "ones", "0", "thousands", "0", "more", "1", "v", "6")
				a.keeps(a.edit(file, "\tCOUNT(more, 1000000)\n", "", "more / 1000000 < t, 6)", "more, 7)"), "ones", "0", "thousands", "0", "v", "7")
				a.keeps(a.edit(file, "// one\n// three\n", "", "(ones, 1 * (t > 0))", "(ones, 1)", "(thousands, 1000 * (t > 0))", "(thousands, 1000)", "more, 7)", "more, 0)"), "ones", "0", "thousands", "0", "v", "0")
				a.refused(a.edit(file, "\tCOUNT(ones, 1)\n\tCOUNT(thousands, 1000)\n", "\tCOUNT(ones, 1)\n\tif (t > 0) {\n\t\tCOUNT(ones, 1)\n\t}\n\tones /= 2;\n\tCOUNT(ones, 1)\n\tCOUNT(thousands, 1000 * 1)\n\tCOUNT(more, 1)\n"),
					"it isn't clear which is which now")
				a.want(a.next(), "ones", "0", "thousands", "0")
			})
		})
	}
}

// Both files have a copy of the function in the header, and the program has one.
func TestVariablesNamedByLineInHeader(t *testing.T) {
	t.Parallel()
	for _, o := range []string{"-O0", "-O2"} {
		t.Run(o, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": madeMain, "count.h": "#pragma once\n" + madeMacros + `#define COUNT(slot, by) static long CAT(hits_, __LINE__); slot = CAT(hits_, __LINE__) += (by);
template <class T> T both(T with) {
	long ones, thousands;
	COUNT(ones, 1)
	COUNT(thousands, 1000)
	return ones + thousands * 1000 + with;
}
struct Counted {
	long n;
	Counted() { COUNT(n, 1) }
};
`, "b.cpp": "#include \"count.h\"\nlong other() { return both<long>(0) + both<int>(0) * 0 + Counted().n * 0; }\n",
				"a.cpp": `#include "count.h"
long other();
extern "C" void show(long t) {
	long n = both<long>(0), k = other();
	printf("first=%ld second=%ld int=%ld made=%ld v=%d\n", n - (2 * t - 1) * 1000001, k - 2 * t * 1000001, both<int>(0) - 2 * t * 1000001 % 4294967296 * 0 > 0, Counted().n - 2 * t, 0);
}
`}, func(string) []string { return []string{"-g", o} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "first", "0", "second", "0", "made", "0")
			a.keeps(a.edit("count.h", "template <class T>", "// one\ntemplate <class T>"), "first", "0", "second", "0", "made", "0")
			a.keeps(a.edit("count.h", "\tCOUNT(ones, 1)\n\tCOUNT(thousands, 1000)\n", "\tCOUNT(thousands, 1000)\n\tCOUNT(ones, 1)\n"), "first", "0", "second", "0", "made", "0")
			a.keeps(a.edit("a.cpp", "v=%d\\n", "w=%d\\n"), "first", "0", "second", "0", "made", "0", "w", "0")
			a.keeps(a.edit("count.h", "// one\n", "", "\tCOUNT(thousands, 1000)\n\tCOUNT(ones, 1)\n", "\tCOUNT(ones, 1)\n\tCOUNT(thousands, 1000)\n"), "first", "0", "second", "0", "made", "0")
		})
	}
}

// The program keeps pointers to these functions, and each has a count.
func TestFunctionsNamedByLine(t *testing.T) {
	t.Parallel()
	for name, number := range map[string]string{"line": "__LINE__", "counter": "__COUNTER__"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			eachMade(t, map[string]string{"a.c": madeMacros + `#define TASK(at, text) TASK_(at, text, CAT(task_, ` + number + `), CAT(calls_, ` + number + `))
#define TASK_(at, text, name, count) static long count; static long name(long); static struct { const char *title; long (*run)(long); long *calls; } at = {text, name, &count}; static long name(long n)
#define DEF(n) static long fixed##n(void) { static long count##n; return count##n += n; }
static long (*volatile kept[2])(long);
TASK(add, "add") { return n + 1; }
TASK(twice, "twice") { return n * 2; }
DEF(1)
DEF(2)
void show(long t) {
	if (!kept[0]) { kept[0] = add.run; kept[1] = twice.run; }
	++*add.calls; *twice.calls += 1000;
	printf("add=%ld twice=%ld ones=%ld thousands=%ld one=%ld two=%ld\n", kept[0](10), kept[1](10), *add.calls - t, *twice.calls / 1000 - t, fixed1() - t, fixed2() / 2 - t);
}
`}, func(t *testing.T, a *app, file string) {
				same := []string{"ones", "0", "thousands", "0", "one", "0", "two", "0"}
				a.want(a.next(), append(same, "add", "11", "twice", "20")...)
				a.keeps(a.edit(file, "static long (*volatile", "// one\nstatic long (*volatile", "n + 1;", "n + 2;"), append(same, "add", "12", "twice", "20")...)
				const add, twice = "TASK(add, \"add\") { return n + 2; }\n", "TASK(twice, \"twice\") { return n * 2; }\n"
				a.keeps(a.edit(file, add+twice, twice+add, "DEF(1)\nDEF(2)", "DEF(2)\nDEF(1)"), append(same, "add", "12", "twice", "20")...)
				a.keeps(a.edit(file, "// one\n", "", "n * 2;", "n * 3;"), append(same, "add", "12", "twice", "30")...)
			})
		})
	}
}

// What is new begins with its initial value, and what comes back has its own again.
func TestVariablesNamedByLineComeAndGo(t *testing.T) {
	t.Parallel()
	const (
		load = "\tEVERY(INFO, load)\n"
		save = "\tEVERY(INFO, save)\n"
		sync = "\tEVERY(INFO, sync)\n"
		warn = "\tEVERY(WARN, warned)\n"
	)
	eachMade(t, map[string]string{"b.c": "int other(void) { return 1; }\n", "a.c": madeMacros + `int other(void);
#define EVERY(level, what) { static long CAT(hits_, __LINE__); what = level + ++CAT(hits_, __LINE__); }
enum { INFO, WARN };
void show(long t) {
	long load = t, save = t, sync = 0, warned = 0;
` + load + save + `	printf("load=%ld save=%ld sync=%ld other=%d v=%d\n", load - t, save - t, sync > 0 && sync < t, other(), 0);
}
`}, func(t *testing.T, a *app, file string) {
		a.want(a.next(), "load", "0", "save", "0")
		a.keeps(a.edit(file, save, "", load, sync+warn+load, "other(), 0", "other(), 1"), "load", "0", "sync", "1", "v", "1")
		a.keeps(a.edit(file, sync+warn+load, load, "other(), 1", "other(), 2"), "load", "0", "v", "2")
		a.keeps(a.edit(file, load, load+sync, "other(), 2", "other(), 3"), "load", "0", "sync", "1", "v", "3")
		said := a.edit(file, load+sync, save+load, "other(), 3", "other(), 0")
		if !strings.HasPrefix(said, "hcc ✓ patched") {
			t.Fatal(said)
		}
		if st := a.next(); st["load"] != "0" || !strings.HasPrefix(st["save"], "-") {
			t.Errorf("save goes on where it was: %v", st)
		}
		const others = "\tEVERY(INFO * 2, sync)\n\tEVERY(WARN * 3, warned)\n"
		a.refused(a.edit(file, save, others), "it isn't clear which is which now")
		a.keeps(a.edit(strings.Replace(file, "a", "b", 1), "return 1", "return 2"), "load", "0", "other", "2", "v", "0")
		a.keeps(a.edit(file, others, save, "other(), 0", "other(), 4"), "load", "0", "v", "4")
	})
}

// The functions with the variables get other parameters or another file.
func TestFunctionsWithVariablesNamedByLine(t *testing.T) {
	t.Parallel()
	const (
		macros = madeMacros + "#define EVERY(what) { static long CAT(hits_, __LINE__); what = ++CAT(hits_, __LINE__) - t; }\n"
		loc    = "static long loc(long t) {\n\tlong n;\n\tEVERY(n)\n\treturn n;\n}\n"
		put    = "struct Out {\n\tlong put(long t) {\n\t\tlong n;\n\t\tEVERY(n)\n\t\treturn n;\n\t}\n\tlong put(const char *, long t = 0) {\n\t\tlong text;\n\t\tEVERY(text)\n\t\treturn text;\n\t}\n};\n"
	)
	for _, o := range []string{"-O0", "-O2"} {
		t.Run(o, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": madeMain, "m.h": "#pragma once\n" + macros, "b.cpp": "#include \"m.h\"\n\n\nlong step(long t) {\n\tlong n;\n\tEVERY(n)\n\treturn n;\n}\n",
				"a.cpp": "#include \"m.h\"\nlong step(long);\n" + put + loc + `extern "C" void show(long t) {
	Out o;
	printf("loc=%ld step=%ld one=%ld two=%ld v=%d\n", loc(t), step(t), o.put(t), o.put("", t), 0);
}
`}, func(string) []string { return []string{"-g", o} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			same := []string{"loc", "0", "step", "0", "one", "0", "two", "0"}
			a.want(a.next(), same...)
			a.keeps(a.edit("a.cpp", "struct Out", "\nstruct Out", "t), 0)", "t), 1)"), append(same, "v", "1")...)
			a.refused(a.edit("a.cpp", "put(long t)", "put(long t, int = 0)", "put(const char *, long t = 0)", "put(const char *, long t = 0, int = 0)"), "it isn't clear which is which now")
			a.want(a.next(), same...)
			a.edit("a.cpp", "put(long t, int = 0)", "put(long t)", "put(const char *, long t = 0, int = 0)", "put(const char *, long t = 0)")
			said := a.hears(func() {
				for file, to := range map[string][2]string{"b.cpp": {"long step", strings.TrimPrefix(loc, "static ") + "long step"}, "a.cpp": {loc, "long loc(long);\n"}} {
					b, err := os.ReadFile(filepath.Join(a.dir, file))
					if err != nil {
						t.Fatal(err)
					}
					a.write(file, strings.Replace(string(b), to[0], to[1], 1))
				}
			})
			if o == "-O0" && !a.blind(said) {
				a.keeps(said, same...)
			} else if o != "-O0" && !strings.Contains(said, "is in b.cpp now") {
				t.Error(said)
			}
			a.want(a.next(), same...)
		})
	}
}

// The variables have one name, and what tells them apart isn't in the first line of
// the macro calls.
func TestMacrosOverSeveralLines(t *testing.T) {
	t.Parallel()
	const ones, thousands = "\tCOUNT(\n\t\tones, 1);\n", "\tCOUNT(\n\t\tthousands,\n\t\t1000);\n"
	eachMade(t, map[string]string{"a.c": `#include <stdio.h>
#define COUNT(slot, by) do { static long hits; slot = hits += (by); } while (0)
void show(long t) {
	long ones, thousands;
` + ones + thousands + `	printf("ones=%ld thousands=%ld v=%d\n", ones - t, thousands / 1000 - t, 0);
}
`}, func(t *testing.T, a *app, file string) {
		a.want(a.next(), "ones", "0", "thousands", "0")
		a.refused(a.edit(file, ones+thousands, thousands+ones), "it isn't clear which is which now")
		a.want(a.next(), "ones", "0", "thousands", "0")
		a.edit(file, thousands+ones, ones+thousands)
		a.keeps(a.edit(file, "\t\t1000);", "\t\t1000 * 1);", "- t, 0)", "- t, 1)"), "ones", "0", "thousands", "0", "v", "1")
		a.keeps(a.edit(file, "COUNT(\n\t\tones", "COUNT(ones", "- t, 1)", "- t, 2)"), "ones", "0", "thousands", "0", "v", "2")
	})
}
