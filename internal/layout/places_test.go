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
