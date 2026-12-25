package layout

import (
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
#line 1 "/elsewhere/b.cpp"
int moved() {
	auto f = [](int x) {
		return x;
	};
	n::S s;
	return f(1) + s.inside() + s.outside() + hidden() + twice(2) + in_header() + deep::secret() + same(1) + same(1L);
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
		{"_Z5movedv", obj.Place{File: "/elsewhere/b.cpp", Line: 1}},
	} {
		if runtime.GOOS == "darwin" {
			c.symbol = "_" + c.symbol
		}
		if since15 := strings.Replace(c.symbol, "N_1", "N_1L", 1); got[since15].Line != 0 { // gcc 15 marks it as static, too
			c.symbol = since15
		}
		if p := got[c.symbol]; p != c.want {
			t.Errorf("%s is at %v, want %v", c.symbol, p, c.want)
		}
	}
	lambda := false
	for n, p := range got {
		lambda = lambda || strings.Contains(n, "_ZZ5movedv") && p == (obj.Place{File: "/elsewhere/b.cpp", Line: 2})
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
`), 0o600)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	for _, level := range []string{"-O0", "-O2"} {
		if out, err := exec.Command(cxx, "-g", level, "-ffunction-sections", "-c", src, "-o", o).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		_, got, err := Places(o)
		if err != nil {
			t.Fatal(err)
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
