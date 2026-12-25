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
	got, err := Places(o)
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
	got, err := Places(object)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		symbol string
		want   Place
	}{
		{"_Z9in_headerv", Place{header, 2}},
		{"_ZN1n1SC2Ev", Place{source, 8}},
		{"_ZN1n1S6insideEv", Place{source, 5}},
		{"_ZN1n1S7outsideEv", Place{source, 9}},
		{"_ZL6hiddenv", Place{source, 11}},
		{"plain", Place{source, 12}},
		{"_Z5twiceIiET_S0_", Place{source, 13}},
		{"_ZN4deep12_GLOBAL__N_16secretEv", Place{source, 14}},
		{"_ZL4samei", Place{source, 15}},
		{"_ZL4samel", Place{source, 16}},
		{"_Z5movedv", Place{"/elsewhere/b.cpp", 1}},
	} {
		if runtime.GOOS == "darwin" {
			c.symbol = "_" + c.symbol
		}
		if p := got[c.symbol]; p != c.want {
			t.Errorf("%s is at %v, want %v", c.symbol, p, c.want)
		}
	}
	lambda := false
	for n, p := range got {
		lambda = lambda || strings.Contains(n, "_ZZ5movedv") && p == (Place{"/elsewhere/b.cpp", 2})
	}
	if !lambda {
		t.Errorf("the lambda isn't in %v", got)
	}
}
