package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const matched = `
#include <cstdio>
#include <stdexcept>
#include <string>
#include <vector>
#define FN __attribute__((noinline))
thread_local int each;
extern thread_local int far;
static int counter;
extern "C" int printf(const char *, ...);
FN int choice(int x) {
	switch (x) {
	case 0: return printf("a");
	case 1: return counter++;
	case 2: return each++;
	case 3: return far++;
	case 4: return 9;
	case 5: return x / 3;
	}
	return 0;
}
FN int loop(int n) {
	int s = 0;
	for (int i = 0; i < n; i++) s += i * choice(i);
	return s;
}
FN std::string text(int n) {
	if (n > 100) throw std::runtime_error("too much " + std::to_string(n));
	return std::string(n, 'x') + std::to_string(loop(n));
}
FN double mean(const std::vector<double> &v) {
	double s = 0;
	for (double d : v) s += d;
	return v.empty() ? 0.0 : s / (double)v.size();
}
FN int guarded(int n) {
	try {
		return (int)text(n).size();
	} catch (const std::exception &e) {
		return -(int)std::string(e.what()).size();
	}
}
int main(int argc, char **) {
	return guarded(argc) + (int)mean({1.0, 2.0}) + (stdout == nullptr);
}
`

// An optimised program is only patched if its code is what the compiler gives
// for the sources. Linking changes some of it.
func TestMatches(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads an ELF program")
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(cxx, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	for n, s := range map[string]string{"a.cpp": matched, "b.cpp": "thread_local int far = 3;\n"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// compare returns how many functions there are, and which differ.
	compare := func(level string, flags ...string) (n int, differ []string) {
		run("-g", level, "-ffunction-sections", "-fdata-sections", "-c", "a.cpp", "-o", "ours.o")
		run(append(flags, "-g", level, "a.cpp", "b.cpp", "-o", "app")...)
		im, err := Open(filepath.Join(dir, "app"))
		if err != nil {
			t.Fatal(err)
		}
		f, err := obj.OpenOptimised(filepath.Join(dir, "ours.o"))
		if err != nil {
			t.Fatal(err)
		}
		units, _ := im.Find(filepath.Join(dir, "a.cpp"))
		if len(units) != 1 {
			t.Fatalf("a.cpp is %v", units)
		}
		locals := im.Locals(units[0])
		for _, a := range f.Atoms {
			if a.Kind != obj.Text || a.Name() == "" || a.Names[0].Weak {
				continue
			}
			y, ok := im.Globals[a.Name()]
			if !a.Names[0].Global {
				y, ok = locals[a.Name()]
			}
			if !ok {
				continue
			}
			n++
			if !a.Matches(im.Code(y.Addr, y.Size), runtime.GOARCH == "arm64") {
				differ = append(differ, a.Name())
			}
		}
		return n, differ
	}
	for _, level := range []string{"-Og", "-O1", "-O2", "-O3", "-Os"} {
		if n, differ := compare(level); n < 6 || len(differ) > 0 {
			t.Errorf("%s: of %d functions these differ: %v", level, n, differ)
		}
	}
	others := []string{"-DEXTRA", "-fno-tree-vectorize", "-funroll-all-loops", "-fno-omit-frame-pointer"}
	if runtime.GOARCH == "arm64" {
		others = append(others, "-fstack-protector-all") // clang makes the same code with the rest
	}
	if _, differ := compare("-O2", others...); len(differ) == 0 {
		t.Error("a program built with other options looks the same")
	}
}
