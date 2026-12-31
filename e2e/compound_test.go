package e2e

import (
	"os"
	"strings"
	"testing"
)

const literalsMain = `#include <stdio.h>
#include <unistd.h>
struct pin { const char *label; int *level; };
struct dev { const char *name; int step; int *total; const struct pin *pins; };
#define NONE 0
int still; // the compiler can't know that it stays 0
static const struct dev devs[] = { ROWS };
static int *lone = (int[]){500, 0};
static int *const fixed = (int[1]){600};
__attribute__((noinline)) int other(void) { return 1 + still; }
__attribute__((noinline)) void show(int tick) {
	printf("tick=%d ", tick);
	for (unsigned i = 0; i < sizeof devs / sizeof *devs; i++) {
		const struct dev *d = &devs[i];
		printf("%s=%d ", d->name, *d->total += d->step + still);
		for (const struct pin *p = d->pins; p && p->label; p++) printf("%s=%d ", p->label, *p->level += still);
	}
	printf("lone=%d fixed=%d other=%d\n", *lone += still, *fixed += still, other());
	fflush(stdout);
}
int main(void) { for (int tick = 1;; tick++) { show(tick); usleep(20000); } }
`

func literals(rows ...string) string {
	return strings.Replace(literalsMain, "ROWS", strings.Join(rows, ", "), 1)
}

// Compound literals have no name, and compilers number them in the order of
// the file. The rows of a table must keep their own.
func TestLiterals(t *testing.T) {
	t.Parallel()
	const (
		ones  = `{ "ones", 0, (int[1]){1000}, NONE }`
		twos  = `{ "twos", 0, (int[1]){1000}, (const struct pin[]){ { "left", (int[1]){2100} }, { "right", (int[1]){2200} }, { 0 } } }`
		tens  = `{ "tens", 0, (int[1]){3000}, NONE }`
		fives = `{ "fives", 0, (int[1]){1000}, NONE }`
	)
	const why = "changed places"
	for _, optimise := range []string{"-O0", "-O2"} {
		t.Run(optimise, func(t *testing.T) {
			t.Parallel()
			if optimise == "-O2" && clang(t) {
				t.Skip("clang leaves the table out: TestLiteralsLeftOut")
			}
			a := buildFiles(t, map[string]string{"main.c": literals(strings.Replace(ones, "0,", "1,", 1), twos)}, func(string) []string { return []string{"-g", optimise} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.next()
			save := func(rows ...string) string { return a.both(map[string]string{"main.c": literals(rows...)}) }
			said := save(ones, twos)
			a.patched(said, "show", "*")
			total := a.next()["ones"]
			if total == "1000" {
				t.Fatal("ones began again")
			}
			steady := func(pairs ...string) {
				t.Helper()
				a.want(a.next(), append([]string{"ones", total, "twos", "1000", "left", "2100", "right", "2200", "lone", "500", "fixed", "600"}, pairs...)...)
			}
			steady()
			a.refused(save(twos, ones), why)
			steady()
			a.refused(save(tens, ones, twos), why)
			a.refused(save(twos, tens), why)
			a.refused(save(ones, strings.NewReplacer(`{ "left", (int[1]){2100} }, { "right", (int[1]){2200} }`, `{ "right", (int[1]){2200} }, { "left", (int[1]){2100} }`).Replace(twos)), why)
			steady()
			a.patched(save(ones, twos, tens), "show", "*")
			steady("tens", "3000")
			if optimise == "-O0" { // else hcc takes something for a pointer to the table of the save before
				a.patched(save(ones, twos), "show", "*")
				steady()
				a.refused(save(ones, twos, fives), why)
				a.patched(save(ones, twos, tens), "show", "*")
				steady("tens", "3000")
			}
			said = a.edit("main.c", "return 1 +", "return 2 +")
			if a.blind(said) {
				steady("tens", "3000", "other", "1")
				return
			}
			a.patched(said, "other", "*")
			steady("tens", "3000", "other", "2")
			said = a.edit("main.c", "{500, 0}", "{501, 0}")
			contains(t, said, "kept the current value of *lone;")
			steady("tens", "3000", "other", "2")
		})
	}
}

// A literal belongs to the variable that points to it.
func TestLiteralsOfVariables(t *testing.T) {
	t.Parallel()
	const main = `#include <stdio.h>
#include <unistd.h>
int still; // the compiler can't know that it stays 0
static int *a = (int[]){1, 2};
LINE
__attribute__((noinline)) void show(int tick) { printf("tick=%d a=%d,%d v=%d,%d\n", tick, a[0] += still, a[1], v[0] += still, v[1]); fflush(stdout); }
int main(void) { for (int tick = 1;; tick++) { show(tick); usleep(20000); } }
`
	with := func(line string) string { return strings.Replace(main, "LINE", line, 1) }
	for _, optimise := range []string{"-O0", "-O2"} {
		t.Run(optimise, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.c": with("static int *x = (int[]){5, 5};\n#define v x")}, func(string) []string { return []string{"-g", optimise} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "a", "1,2", "v", "5,5")
			if optimise == "-O2" && clang(t) { // it leaves out both pointers
				a.refused(a.both(map[string]string{"main.c": with("static int *b = (int[]){7, 8};\n#define v b")}), "nothing says which variable leads to an unnamed array or struct")
				a.want(a.next(), "a", "1,2", "v", "5,5")
				return
			}
			a.patched(a.both(map[string]string{"main.c": with("static int *b = (int[]){7, 8};\n#define v b")}), "show", "*")
			a.want(a.next(), "a", "1,2", "v", "7,8")
			a.patched(a.both(map[string]string{"main.c": with("static int *x = (int[]){5, 5};\n#define v x")}), "show", "*")
			a.want(a.next(), "a", "1,2", "v", "5,5")
		})
	}
}

// A driver gets another name, and nothing else changes.
func TestLiteralRenamed(t *testing.T) {
	t.Parallel()
	const twos = `{ "twos", 1000, (int[1]){0}, NONE }`
	a := buildFiles(t, map[string]string{"main.c": literals(`{ "ones", 1, (int[1]){5000}, NONE }`, twos)}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	total := a.next().num("ones")
	a.patched(a.both(map[string]string{"main.c": literals(`{ "uno", 1, (int[1]){5000}, NONE }`, twos)}), "show", "*")
	if st := a.next(); st.num("uno") <= total || st.num("uno") > 5000+st.num("tick") {
		t.Errorf("the value isn't the one of before: %v", st)
	}
	a.refused(a.both(map[string]string{"main.c": literals(twos, `{ "uno", 1, (int[1]){5000}, NONE }`)}), "changed places")
	a.refused(a.both(map[string]string{"main.c": literals(`{ "tens", 10, (int[1]){5000}, NONE }`, twos)}), "changed places")
}

// Optimised by clang, a short table is only in the code that uses it.
func TestLiteralsLeftOut(t *testing.T) {
	t.Parallel()
	if !clang(t) {
		t.Skip("gcc keeps the table")
	}
	const ones, twos = `{ "ones", 1, (int[1]){1000}, NONE }`, `{ "twos", 0, (int[1]){1000}, NONE }`
	a := buildFiles(t, map[string]string{"main.c": literals(ones, twos)}, func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.next()
	a.refused(a.both(map[string]string{"main.c": literals(twos, ones)}), "nothing says which variable leads to an unnamed array or struct")
	a.want(a.next(), "twos", "1000")
	a.refused(a.both(map[string]string{"main.c": literals(ones, twos, `{ "tens", 0, (int[1]){3000}, NONE }`)}), "nothing says which variable leads to an unnamed array or struct")
	a.want(a.next(), "twos", "1000")
	said := a.both(map[string]string{"main.c": strings.Replace(literals(ones, twos), "return 1 +", "return 2 +", 1)})
	if a.blind(said) {
		a.want(a.next(), "twos", "1000", "other", "1")
		return
	}
	a.patched(said, "other", "*")
	a.want(a.next(), "twos", "1000", "other", "2")
}

// A table can go to another file, and nobody may change its rows on the way.
func TestLiteralsInOtherFile(t *testing.T) {
	t.Parallel()
	const (
		ones = `{ "ones", 1, (int[1]){1000}, NONE }`
		twos = `{ "twos", 0, (int[1]){1000}, NONE }`
	)
	main := literals(ones, twos)
	table := main[strings.Index(main, "static const struct dev devs"):strings.Index(main, "int main")]
	top, _, _ := strings.Cut(main, "int still;")
	end := main[strings.Index(main, "int main"):]
	top += "extern int still;\n"
	files := func(first, second string) map[string]string {
		return map[string]string{"main.c": top + "int still;\nvoid show(int tick);\n" + first + end, "part.c": top + "void part(void) {}\n" + second}
	}
	swapped := strings.Replace(table, ones+", "+twos, twos+", "+ones, 1)
	a := buildFiles(t, files(table, ""), func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.next()
	a.refused(a.both(files("", swapped)), "changed places")
	a.want(a.next(), "twos", "1000")
	said := a.both(files("", table))
	if a.blind(said) {
		return
	}
	a.patched(said, "*")
	if st := a.next(); st["ones"] == "1000" || st["ones"] == "1001" || st["twos"] != "1000" {
		t.Errorf("a value began again: %v", st)
	}
}
