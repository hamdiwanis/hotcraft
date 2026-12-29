package e2e

import (
	"os"
	"strings"
	"testing"
)

const temporariesMain = `#include <cstdio>
#include <unistd.h>
struct Dev { const char *name; int step; long &&total; };
int still; // the compiler can't know that it stays 0
long spare = 7000;
__attribute__((noinline)) long later(long n) { return n + still; }
static const Dev devs[] = { ROWS };
static long &&lone = 500;
static const Dev made[] = { { "made", 0, later(600) }, { "more", 0, later(700) } };
thread_local const Dev own[] = { { "own", 0, later(800) }, { "last", 0, later(900) } };
__attribute__((PRINT)) inline void print(const Dev *d, int n) { for (int i = 0; i < n; i++) printf("%s=%ld ", d[i].name, d[i].total += d[i].step + still); }
#define ALL(table) print(table, sizeof table / sizeof *table)
__attribute__((noinline)) int other() { return 1 + still; }
__attribute__((noinline)) void show(int tick) {
	static const Dev in[] = { { "in", 0, 10L }, { "out", 0, 20L } };
	printf("tick=%d ", tick);
	ALL(devs), ALL(made), ALL(own), ALL(in);
	printf("lone=%ld other=%d\n", lone += still, other());
	fflush(stdout);
}
int main() { for (int tick = 1;; tick++) { show(tick); usleep(20000); } }
`

// A reference in a table keeps a temporary object alive. Compilers number those
// of a variable, and a row must not get the value of another.
func TestTemporaries(t *testing.T) {
	t.Parallel()
	const (
		ones  = `{ "ones", 0, 0L }`
		twos  = `{ "twos", 0, 2000L }`
		tens  = `{ "tens", 0, 3000L }`
		fives = `{ "fives", 0, 5000L }`
	)
	with := func(rows ...string) string {
		return strings.Replace(temporariesMain, "ROWS", strings.Join(rows, ", "), 1)
	}
	for _, c := range [][2]string{{"-O0", "noinline"}, {"-O2", "noinline"}, {"-O2", "always_inline"}} {
		optimise, leftOut := c[0], c[1] == "always_inline" // the tables are only in the code then
		with := func(rows ...string) string { return strings.Replace(with(rows...), "PRINT", c[1], 1) }
		t.Run(c[0]+" "+c[1], func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": with(strings.Replace(ones, "0,", "1,", 1), twos)}, func(string) []string { return []string{"-g", optimise} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.next()
			save := func(rows ...string) string { return a.both(map[string]string{"main.cpp": with(rows...)}) }
			said := save(ones, twos)
			if a.blind(said) {
				return
			}
			if leftOut && strings.Contains(said, "not patched") { // some compilers keep the table
				a.refused(said, "nothing says which variable leads to an unnamed array or struct")
				a.refused(save(twos, strings.Replace(ones, "0,", "1,", 1)), "nothing says which variable leads to an unnamed array or struct")
				said = a.both(map[string]string{"main.cpp": strings.Replace(with(strings.Replace(ones, "0,", "1,", 1), twos), "return 1 +", "return 2 +", 1)})
				if !a.blind(said) {
					a.patched(said, "other()", "*")
					a.want(a.next(), "twos", "2000", "other", "2")
				}
				return
			}
			a.patched(said, "show(int)", "*")
			total := a.next()["ones"]
			if total == "0" {
				t.Fatal("ones began again")
			}
			steady := func(pairs ...string) {
				t.Helper()
				a.want(a.next(), append([]string{"ones", total, "twos", "2000", "made", "600", "more", "700", "own", "800", "last", "900", "in", "10", "out", "20", "lone", "500"}, pairs...)...)
			}
			steady()
			a.refused(save(twos, ones), "elements of devs changed places")
			steady()
			if leftOut { // or keep it only with some numbers of rows
				return
			}
			a.refused(save(tens, ones, twos), "elements of devs changed places")
			a.refused(save(twos), "elements of devs changed places")
			a.refused(save(`{ "ones", 0, static_cast<long &&>(spare) }`, twos), "a temporary object that devs refers to is another one now")
			steady()
			a.patched(save(ones, twos, tens), "*")
			steady("tens", "3000")
			if optimise == "-O0" {
				a.patched(save(ones, twos), "*")
				steady()
				a.refused(save(ones, twos, fives), "elements of devs changed places")
				a.patched(save(ones, twos, tens), "*")
				steady("tens", "3000")
			}
			said = a.edit("main.cpp", "return 1 +", "return 2 +")
			if a.blind(said) {
				return
			}
			a.patched(said, "other()", "*")
			steady("tens", "3000", "other", "2")
			a.patched(a.edit("main.cpp", `"tick=%d "`, `"tick=%d edited=1 "`), "show(int)", "*")
			steady("tens", "3000", "edited", "1")
		})
	}
}
