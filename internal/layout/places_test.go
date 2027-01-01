package layout

import (
	"cmp"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestPlaces(t *testing.T) {
	dir := t.TempDir()
	src, o := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
	os.WriteFile(filepath.Join(dir, "a.h"), []byte("\ninline int in_header(int x) { return x; }\n"), 0o644)
	os.WriteFile(src, []byte(`#include "a.h"
struct Member { ~Member(); };
struct Game {
	Member m;
	int points = 0;
	int inside() { return points; }
	int outside();
	template <class T> T as() { return T(points); }
};
Member::~Member() {}
int Game::outside() { return inside(); }
static int hidden() {
	return 1;
}
extern "C" int in_c() { return hidden(); }
int lambdas(int n) {
	auto plain = [](int x) {
		return x;
	};
	auto generic = [](auto x) { return x; };
	return plain(n) + generic(n);
}
int main() {
	Game g;
	return in_header(1) + g.outside() + g.as<int>() + lambdas(2);
}
`), 0o644)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if out, err := exec.Command(cxx, "-std=c++17", "-g", "-O0", "-ffunction-sections", "-c", src, "-o", o).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got, _, err := Places(o)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{
		"_Z9in_headeri": 2, "_ZN6MemberD2Ev": 10, "_ZN4Game6insideEv": 6, "_ZN4Game7outsideEv": 11, "_ZN4Game2asIiEET_v": 8,
		"_ZL6hiddenv": 12, "in_c": 15, "_Z7lambdasi": 16, "main": 23,
	}
	bodies := map[int]bool{}
	for n, p := range got {
		if runtime.GOOS == "darwin" {
			n = strings.TrimPrefix(n, "_")
		}
		switch {
		case strings.HasPrefix(n, "_ZZ7lambdasi"):
			bodies[p.Line] = true
		case n == "_ZN6MemberD1Ev":
		case want[n] != p.Line:
			t.Errorf("%s is at %s:%d, want line %d", n, p.File, p.Line, want[n])
		}
		delete(want, n)
	}
	if len(want) > 0 {
		t.Errorf("not found: %v", want)
	}
	if lines := slices.Sorted(maps.Keys(bodies)); !slices.Equal(lines, []int{17, 20}) {
		t.Errorf("lambdas at %v, want lines 17 and 20", lines)
	}
}

func TestPlacesInScopes(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	header, source := filepath.Join(dir, "a.h"), filepath.Join(dir, "a.cpp")
	os.WriteFile(header, []byte(`#include <vector>
inline int in_header() { return 1; }
`), 0o600)
	os.WriteFile(source, []byte(`#include "a.h"
namespace n {
struct S {
	S();
	int inside() { return 2; }
	int outside();
};
S::S() {}
int S::outside() { return 3; }
}
static int hidden() { return 4; }
extern "C" int plain() { return 5; }
template <class T> T twice(T x) { return x + x; }
namespace deep { namespace { int secret() { return 6; } } }
static int same(int x) { return x; }
static int same(long x) { return x; }
static int newer() __asm__("_ZN12_GLOBAL__N_1L5newerEv");
static int newer() { return 7; }
#line 1 "/elsewhere/b.cpp"
int moved() {
	auto f = [](int x) {
		return x;
	};
	n::S s;
	return f(1) + s.inside() + s.outside() + hidden() + twice(2) + in_header() + deep::secret() + same(1) + same(1L) + newer();
}
`), 0o600)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	object := filepath.Join(dir, "a.o")
	cmd := exec.Command(cxx, "-g", "-O0", "-c", "a.cpp", "-o", object)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got, _, err := Places(object)
	if err != nil {
		t.Fatal(err)
	}
	newer := "_ZN12_GLOBAL__N_15newerEv"
	if runtime.GOOS == "darwin" {
		newer = "ZN12_GLOBAL__N_1L5newerEv"
	}
	for _, c := range []struct {
		symbol string
		want   obj.Place
	}{
		{"_Z9in_headerv", obj.Place{File: header, Line: 2}},
		{"_ZN1n1SC2Ev", obj.Place{File: source, Line: 8}},
		{"_ZN1n1S6insideEv", obj.Place{File: source, Line: 5}},
		{"_ZN1n1S7outsideEv", obj.Place{File: source, Line: 9}},
		{"_ZL6hiddenv", obj.Place{File: source, Line: 11}},
		{"plain", obj.Place{File: source, Line: 12}},
		{"_Z5twiceIiET_S0_", obj.Place{File: source, Line: 13}},
		{"_ZN4deep12_GLOBAL__N_16secretEv", obj.Place{File: source, Line: 14}},
		{"_ZL4samei", obj.Place{File: source, Line: 15}},
		{"_ZL4samel", obj.Place{File: source, Line: 16}},
		{newer, obj.Place{File: source, Line: 18}},
		{"_Z5movedv", obj.Place{File: "/elsewhere/b.cpp", Line: 1}},
	} {
		if runtime.GOOS == "darwin" {
			c.symbol = "_" + c.symbol
		}
		p := got[c.symbol]
		if p.Number, p.Single = false, false; p != c.want {
			t.Errorf("%s is at %v, want %v", c.symbol, p, c.want)
		}
	}
	lambda := false
	for n, p := range got {
		lambda = lambda || strings.Contains(n, "_ZZ5movedv") && p.File == "/elsewhere/b.cpp" && p.Line == 2
	}
	if !lambda {
		t.Errorf("the lambda isn't in %v", got)
	}
}

func TestInlined(t *testing.T) {
	dir := t.TempDir()
	src, o := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
	os.WriteFile(src, []byte(`int seen;
__attribute__((always_inline)) inline int inner(int x) { return seen += x; }
__attribute__((always_inline)) inline int outer(int x) { return inner(x) + 1; }
int first(int x) { return outer(x); }
int second(int x) {
	struct Local { int own(int y) { return y; } } l;
	return inner(l.own(x));
}
int third(int x) { return x; }
__attribute__((cold)) void unlikely(int);
int fourth(int x) {
	if (__builtin_expect(x > 3, 0)) {
		unlikely(x);
		unlikely(inner(x));
	}
	return x;
}
int (*also)(int) = inner;
`), 0o600)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	for _, level := range []string{"-O0", "-O2"} {
		if out, err := exec.Command(cxx, "-g", level, "-ffunction-sections", "-c", src, "-o", o).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		own, got, err := Places(o)
		if err != nil {
			t.Fatal(err)
		}
		for n, p := range own {
			if strings.Contains(n, "inner") && !slices.Contains(slices.Concat(slices.Collect(maps.Values(got))...), p) {
				t.Errorf("%s: inner is %v, and its copies are %v", level, p, got)
			}
		}
		for name, want := range map[string][]int{"first": {2, 3}, "second": {2}, "third": nil, "fourth": {2}} {
			var lines []int
			for n, places := range got {
				for _, p := range places {
					if strings.Contains(n, name) && p.Line < 4 {
						lines = append(lines, p.Line)
					}
				}
			}
			if slices.Sort(lines); !slices.Equal(lines, want) {
				t.Errorf("%s: %s has copies of the functions in lines %v, want %v", level, name, lines, want)
			}
		}
	}
}

// A method that a header declares is where the source defines it, however the
// build names the source.
func TestPlacesByName(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"src", "build"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	header, source, object := filepath.Join(dir, "src/a.h"), filepath.Join(dir, "src/a.cpp"), filepath.Join(dir, "a.o")
	os.WriteFile(header, []byte("struct S {\n\tint outside();\n\tint inside() { return 1; }\n};\n"), 0o600)
	os.WriteFile(source, []byte("#include \"a.h\"\n\nint S::outside() { return inside(); }\nint plain() { return [] { return 5; }(); }\n"), 0o600)
	cxx := cmp.Or(os.Getenv("CXX"), "c++")
	for _, c := range [][2]string{{"src", "a.cpp"}, {".", "src/a.cpp"}, {"build", "../src/a.cpp"}, {"build", source}} {
		for _, version := range []string{"-gdwarf-5", "-gdwarf-4"} {
			cmd := exec.Command(cxx, "-g", version, "-O0", "-c", c[1], "-o", object)
			cmd.Dir = filepath.Join(dir, c[0])
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			got, _, err := Places(object)
			if err != nil {
				t.Fatal(err)
			}
			lambda, at := false, map[string]obj.Place{}
			for n, p := range got {
				if runtime.GOOS == "darwin" {
					n = strings.TrimPrefix(n, "_")
				}
				p.Number, p.Single = false, false
				at[n] = p
				lambda = lambda || strings.Contains(n, "plainv") && n != "_Z5plainv" && p == obj.Place{File: source, Line: 4}
			}
			if at["_ZN1S7outsideEv"] != (obj.Place{File: source, Line: 3}) || at["_ZN1S6insideEv"] != (obj.Place{File: header, Line: 3}) || at["_Z5plainv"] != (obj.Place{File: source, Line: 4}) || !lambda {
				t.Errorf("%s in %s, %s: %v", c[1], c[0], version, got)
			}
		}
	}
}

func TestGlobalsOfNothing(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "a.o")
	if b, err := exec.Command("cc", "-x", "c", "-c", "/dev/null", "-o", out).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if all, err := Globals(out); err != nil || len(all) > 0 {
		t.Error(all, err)
	}
}

func TestNumber(t *testing.T) {
	dir := t.TempDir()
	src, o := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
	os.WriteFile(src, []byte(`extern "C" {
typedef int whole; typedef void *any; enum kind { a }; enum class large : long { b }; struct one { int *p; }; struct two { long n; int *p; }; struct four { long n[3]; int *p; };
void none() {}
int integer() { return 1; }
const whole named() { return 1; }
double fraction() { return 1; }
bool yes() { return true; }
kind sort() { return a; }
char letter() { return 1; }
long wide() { return 1; }
any pointer() { return nullptr; }
int &reference() { static int n; return n; }
large huge() { return large::b; }
one whole_struct() { return {}; }
two pair() { return {}; }
four large_struct() { return {}; }
__int128 very_wide() { return 1; }
}
`), 0o600)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if out, err := exec.Command(cxx, "-g", "-w", "-O0", "-c", src, "-o", o).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got, _, err := Places(o)
	if err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]bool{"none": true, "integer": true, "named": true, "fraction": true, "yes": true, "sort": true, "letter": true,
		"wide": false, "pointer": false, "reference": false, "huge": false, "whole_struct": false, "pair": false, "large_struct": false, "very_wide": false} {
		if runtime.GOOS == "darwin" {
			n = "_" + n
		}
		if p, ok := got[n]; !ok || p.Number != want {
			t.Errorf("%s: %v, want %v", n, p, want)
		} else if large := strings.HasSuffix(n, "pair") || strings.HasSuffix(n, "large_struct") || strings.HasSuffix(n, "very_wide"); p.Single == large {
			t.Errorf("%s: %v, and fits into one register: %v", n, p, !large)
		}
	}
}
