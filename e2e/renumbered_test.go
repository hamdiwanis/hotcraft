package e2e

import (
	"os"
	"strings"
	"testing"
)

const storedLambdas = `#include <cstdio>
#include <functional>
#include <unistd.h>
#include <vector>
struct T { const char *name; std::function<long(long)> fn; };
static std::vector<T> all;
static long twice(long n) { return n * 2; }
#define ADD(name, value) all.push_back({name, [](long n) { return value; }});
struct Call { virtual long call(long n) = 0; };
template <class F> struct Holds : Call { F f; Holds(F f) : f(f) {} long call(long n) override { return f(n); } };
static std::vector<Call *> held;
template <class F> static void hold(F f) { held.push_back(new Holds<F>(f)); }
void use(std::function<long(long)> fn) { all.push_back({all.empty() ? "first" : "second", fn}); }
typedef std::initializer_list<std::function<long(long)>> list;
__attribute__((noinline)) static void fill() {
	held.reserve(8);
	// LAMBDAS
}
int main() {
	fill();
	for (int tick = 1;; tick++) {
		printf("tick=%d ", tick);
		for (auto &t : all) printf("%s=%ld ", t.name, t.fn(10));
		for (auto *c : held) printf("held=%ld ", c->call(10));
		puts("end=1");
		fflush(stdout);
		usleep(20000);
	}
}
`

// The program holds each lambda in a std::function. In an optimised file, it
// finds their code by a number that the compiler gives them in the order of the
// source.
func TestStoredLambdas(t *testing.T) {
	t.Parallel()
	row := func(name, value string) string {
		return `all.push_back({"` + name + `", [](long n) { return ` + value + `; }});`
	}
	use := func(value string) string { return `use([](long n) { return ` + value + `; });` }
	both := func(lines ...string) string { return strings.Join(lines, "\n\t") }
	ones := both(row("add", "n + 7"), row("double", "n * 2"))
	type save struct{ text, values string } // no values: refused
	for _, c := range []struct {
		name, first, values string
		saves               []save
	}{
		{"one gone, one edited, one new", ones, "add=17 double=20", []save{
			{both(row("double", "n * 2 + 1"), row("minus", "n - 1")), ""},
			{both(row("add", "n + 8"), row("double", "n * 3")), "add=18 double=30"},
		}},
		{"swapped and edited", ones, "add=17 double=20", []save{{both(row("double", "n * 20"), row("add", "n + 70")), ""}}},
		{"swapped, and back", ones, "add=17 double=20", []save{
			{both(row("double", "n * 2"), row("add", "n + 7")), ""},
			{ones, ""},
			{both(row("add", "n + 7"), row("double", "n * 5")), "add=17 double=50"},
		}},
		{"both edited, and back", ones, "add=17 double=20", []save{
			{both(row("add", "n - 700"), row("double", "twice(n) + 3")), "add=-690 double=23"},
			{both(row("add", "twice(n) + 4"), row("double", "5")), "add=24 double=5"},
			{ones, "add=17 double=20"},
		}},
		{"both edited, without a name", both(use("n + 7"), use("n * 2")), "first=17 second=20", []save{
			{both(use("n + 9"), use("n * 4")), "first=19 second=40"},
			{both(use("n * 5"), use("n - 1")), ""},
		}},
		{"macros edited", both(`ADD("add", n + 7)`, `ADD("double", n * 2)`), "add=17 double=20", []save{
			{both(`ADD("add", n + 9)`, `ADD("double", n * 4)`), "add=19 double=40"},
			{both(`ADD("double", n * 5)`, `ADD("minus", n - 1)`), ""},
		}},
		{"a function that both use", both(row("add", "twice(n) + 7"), row("double", "twice(n)")), "add=27 double=20", []save{
			{"TWICE", "add=37 double=30"},
		}},
		{"gone, and another", "hold([](long n) { return n + 7; });", "held=17", []save{
			{"", "held=17"},
			{"hold([](long n) { return n * 2; });", ""},
			{"hold([](long n) { return n + 7; });", "held=17"},
			{"hold([](long n) { return n + 8; });", "held=18"},
		}},
		{"in a list", "for (auto &fn : list{[](long n) { return n + 7; },\n\t\t[](long n) { return n * 2; }}) use(fn);", "first=17 second=20", []save{
			{"for (auto &fn : list{[](long n) { return n * 2 + 5; },\n\t\t[](long n) { return n - 1; }}) use(fn);", ""},
			{"for (auto &fn : list{[](long n) { return n + 9; },\n\t\t[](long n) { return n * 4; }}) use(fn);", "first=19 second=40"},
		}},
		{"static variables", both(row("ones", "[] { static long c = 1000; return c++ / 1000; }()"), row("twos", "[] { static long c = 2000; return c++ / 1000; }()")), "ones=1 twos=2", []save{
			{both(row("twos", "[] { static long c = 2000; return c++ / 1000 + 5; }()"), row("ones", "[] { static long c = 1000; return c++ / 1000 + 6; }()")), ""},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			with := func(text string) string { return strings.Replace(storedLambdas, "// LAMBDAS", text, 1) }
			a := buildFiles(t, map[string]string{"main.cpp": with(c.first)}, func(string) []string { return []string{"-g", "-O2"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			values := c.values
			a.want(a.next(), pairs(values)...)
			last := with(c.first)
			for i, s := range c.saves {
				is := with(s.text)
				if s.text == "TWICE" {
					is = strings.Replace(last, "n * 2; }", "n * 3; }", 1)
				}
				said := a.both(map[string]string{"main.cpp": is})
				switch {
				case a.blind(said):
					return
				case s.text == "" && !clang(t):
					a.refused(said, "the program may still have a pointer to")
					return
				case s.values == "" && strings.Contains(said, "no function changed"):
				case s.values == "":
					a.refused(said)
					if c.name != "static variables" {
						contains(t, said, "a lambda was added, removed or moved in fill()")
					}
				default:
					a.patched(said, "*")
					last, values = is, s.values
				}
				t.Logf("save %d: %s", i+1, said)
				a.want(a.next(), pairs(values)...)
			}
		})
	}
}

const countingLambdas = `#include <cstdio>
#include <unistd.h>
int numbers[] = {1, 2, 3};
template <class F> static void each(F f) { for (int x : numbers) f(x); }
__attribute__((noinline)) void show(int tick) {
	printf("tick=%d ", tick);
	each([](int x) { static long n = 1000; n++; if (x == 3) printf("a=%ld ", n / 1000); });
	each([](int x) { static long n = 2000; n++; if (x == 3) printf("b=%ld ", n / 1000); });
	printf("v=%d\n", 0);
	fflush(stdout);
}
int main() { for (int tick = 1;; tick++) { show(tick); usleep(100000); } }
`

// gcc copies both bodies into show(), so only their variables have a symbol.
func TestLambdasWithStatics(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": countingLambdas}, func(string) []string { return []string{"-g", "-O2"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "a", "1", "b", "2", "v", "0")
	said := a.edit("main.cpp", `\n", 0)`, `\n", 1)`)
	if a.blind(said) {
		return
	}
	a.patched(said, "show(int)", "*")
	a.want(a.next(), "a", "1", "b", "2", "v", "1")
	a.patched(a.edit("main.cpp", `"a=%ld ", n / 1000`, `"a=%ld ", n / 1000 + 10`), "show(int)", "*")
	a.want(a.next(), "a", "11", "b", "2", "v", "1")
	a.patched(a.edit("main.cpp", "n / 1000 + 10", "n / 1000 + 20", `"b=%ld ", n / 1000`, `"b=%ld ", n / 1000 + 30`), "show(int)", "*")
	a.want(a.next(), "a", "21", "b", "32", "v", "1")
	swapped := strings.NewReplacer(`n = 1000; n++; if (x == 3) printf("a=%ld ", n / 1000)`, `n = 2000; n++; if (x == 3) printf("b=%ld ", n / 1000 + 5)`,
		`n = 2000; n++; if (x == 3) printf("b=%ld ", n / 1000)`, `n = 1000; n++; if (x == 3) printf("a=%ld ", n / 1000 + 6)`).Replace(countingLambdas)
	a.refused(a.both(map[string]string{"main.cpp": swapped}), "a lambda was added, removed or moved in show(int)")
	a.want(a.next(), "a", "21", "b", "32", "v", "1")
	a.patched(a.both(map[string]string{"main.cpp": countingLambdas}), "show(int)", "*")
	a.want(a.next(), "a", "1", "b", "2", "v", "0")
}
