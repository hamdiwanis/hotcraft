package session

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/layout"
)

const proofConf = `#pragma once
#ifdef BIG
struct S { char pad[64]; int v; };
#else
struct S { char pad[4]; int v; };
#endif
#ifndef STEP
#define STEP 3
#endif
enum Mode { slow = STEP, fast };
struct Base { virtual ~Base() {} virtual int go(int n) { return n; } };
template <class T> T twice(T x) { return x + x; }
extern thread_local int each;
extern int many[10];
`

var proofFiles = map[string]string{
	"main.cpp":  "#include \"conf.h\"\nint reads(void *), steps(int), picks(int), plain(int);\nint main(int n, char **) { return n > 5 ? steps(n) + picks(n) + plain(n) + reads(nullptr) : 0; }\n",
	"reads.cpp": "#include \"conf.h\"\nint reads(void *s) { return ((S *)s)->v; }\n",
	"holds.cpp": "#include \"conf.h\"\nS held = {{0}, 7};\n",
	"steps.cpp": "#include \"conf.h\"\nint steps(int n) { return n * n - STEP; }\n",
	"mode.cpp":  "#include \"conf.h\"\nMode mode = fast;\nint modes(int n) { return twice(n); }\n", // code in two places
	"timed.cpp": "#include \"conf.h\"\nconstexpr unsigned hash(const char *s) { return *s ? *s + 31 * hash(s + 1) : 7; }\n#ifndef __OPTIMIZE__\nint timed(int n) { constexpr unsigned at = hash(__TIME__); return n + at; }\n#endif\nint beside(int n) { return n - STEP; }\n",
	"plain.cpp": `#include "conf.h"
#include <stdexcept>
#include <string>
#include <vector>
#include <atomic>
thread_local int each = 4;
int many[10];
static std::atomic<long> count;
static int calls, table[300] = {1, 2, 3};
static const char *const names[] = {"a", "b"};
namespace { struct Own : Base { int n = 5; int go(int k) override { return k + n; } }; }
struct Side { virtual ~Side() { calls++; } virtual int side(int k) { return k; } int s = 3; };
struct Both : Base, Side { ~Both() { calls += t; } int go(int k) override { return k; } int side(int k) override { return k * 3 + t; } int t = 4; };
int picks(int n) {
	switch (n) {
	case 1: return table[4]; case 2: return 5; case 3: return many[7]; case 4: return 2;
	case 5: return 11; case 6: return each; case 7: return 40; case 8: return names[n & 1][0];
	}
	return -1;
}
std::string last;
int plain(int n) {
	Both both;
	Own o;
	Base &b = o;
	Side &side = both;
	n += side.side(n);
	std::vector<std::string> v{"x", "y"};
	auto add = [&](int k) { return b.go(k) + ++calls; };
	double d = n * 1.5;
	if (n > 100 && d < 1e6) throw std::runtime_error("much");
	count += n;
	for (auto &s : v) n += s.size() + many[3]++;
	return add(n) + twice(n) + int(twice(d)) + table[n % 300];
}
`,
}

// unsure builds the program, changes the commands, and returns the files whose
// saves hotcraft will refuse.
func unsure(t *testing.T, by string, options, linked, later []string) map[string]string {
	t.Helper()
	return unsureOf(t, proofFiles, by, options, linked, later)
}

func unsureOf(t *testing.T, files map[string]string, by string, options, linked, later []string) map[string]string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(cmp.Or(by, cxx), args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("%v\n%s", err, out)
		}
	}
	for i, o := range options {
		options[i] = strings.ReplaceAll(o, "DIR", dir)
	}
	write(t, filepath.Join(dir, "conf.h"), proofConf)
	var db []map[string]any
	link := append([]string{"-o", "app"}, linked...)
	for name, text := range files {
		write(t, filepath.Join(dir, name), text)
		run(append(options, "-c", name, "-o", name+".o")...)
		link = append(link, name+".o")
		db = append(db, map[string]any{"directory": dir, "file": name, "arguments": append(append([]string{cxx}, options...), append(later, "-c", name, "-o", name+".o")...)})
	}
	run(link...)
	b, err := json.Marshal(db)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "compile_commands.json"), string(b))
	s, err := Prepare(context.Background(), filepath.Join(dir, "compile_commands.json"), filepath.Join(dir, "app"), Settings{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for f, why := range s.Unsure() {
		out[filepath.Base(f)] = why
	}
	return out
}

func TestOwnCommands(t *testing.T) {
	t.Parallel()
	all := map[string]string{"plain": "-g", "bare": "", "pic": "-g -fPIC", "map": "-g -ffile-prefix-map=DIR=.", "old": "-g -gdwarf-4", "few": "-g1",
		"optimised": "-g -O2", "debugged": "-g -Og", "protected": "-g -fstack-protector-all", "coverage": "-g --coverage", "address": "-g -fsanitize=address",
		"medium": "-g -mcmodel=medium", "undefined": "-g -fsanitize=undefined", "sections": "-g -ffunction-sections -fdata-sections -Wl,--gc-sections"}
	if runtime.GOOS == "linux" {
		for n, o := range map[string]string{"fixed": "-g -fno-pie -no-pie", "bare and fixed": "-fno-pie -no-pie", "split": "-g -gsplit-dwarf", "compressed": "-g -gz", "types": "-g -fdebug-types-section",
			"lld": "-g -fuse-ld=lld", "gold": "-g -fuse-ld=gold", "no relaxing": "-g -Wl,--no-relax", "native": "-g -march=native"} {
			all[n] = o
		}
	}
	for name, options := range all {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := strings.Fields(options)
			for f, why := range unsure(t, "", o, o, nil) {
				t.Errorf("%s: %s", f, why)
			}
		})
	}
}

// The compiler was updated after the build. That gives other code, but the same
// layouts.
func TestOtherCompiler(t *testing.T) {
	t.Parallel()
	for _, cxx := range []string{"g++-11", "g++-12", "g++-13", "g++-14", "clang++-16", "clang++-18", "clang++-20"} {
		if clang := strings.Contains(os.Getenv("CXX"), "clang") || runtime.GOOS == "darwin"; clang != strings.HasPrefix(cxx, "clang") {
			continue
		} else if _, err := exec.LookPath(cxx); err != nil {
			continue
		}
		t.Run(cxx, func(t *testing.T) {
			t.Parallel()
			for f, why := range unsure(t, cxx, []string{"-g"}, nil, nil) {
				t.Errorf("%s: %s", f, why)
			}
			if got := unsure(t, cxx, []string{"-g"}, nil, []string{"-DBIG"}); got["holds.cpp"] == "" || got["reads.cpp"] == "" {
				t.Errorf("not noticed: %q", got)
			}
		})
	}
}

func TestOtherCommands(t *testing.T) {
	t.Parallel()
	const gives = " isn't what the command for FILE in compile_commands.json gives"
	const without = ", and hcc can't tell whether the program has FILE at all"
	holds, bare := "the size of the program's held, 8 bytes,", map[string]string{"reads.cpp": "the program's code of " + symbol("_Z5readsPv")}
	if runtime.GOOS == "darwin" { // its files don't have the sizes of variables
		holds = "the layout of the program's S"
	} else {
		bare["holds.cpp"] = holds
	}
	for _, c := range []struct {
		name, options, later string
		want                 map[string]string
	}{
		{"layout", "-g", "-DBIG", map[string]string{"reads.cpp": "the program's code of " + symbol("_Z5readsPv") + "|the layout of the program's S", "holds.cpp": holds}},
		{"layout without -g", "", "-DBIG", bare},
		{"value", "-g", "-DSTEP=9", map[string]string{"steps.cpp": "the program's code of " + symbol("_Z5stepsi"), "mode.cpp": "the layout of the program's Mode", "timed.cpp": "the program's code of " + symbol("_Z6besidei")}},
		{"time", "-g", `-Wno-builtin-macro-redefined -D__TIME__="12:34:56"`, nil},
		{"layout, optimised", "-g -O2", "-DBIG", map[string]string{"reads.cpp": "the program's code of " + symbol("_Z5readsPv") + "|the layout of the program's S", "holds.cpp": holds}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			o := strings.Fields(c.options)
			got := unsure(t, "", o, o, strings.Fields(c.later))
			gives := gives
			if c.options == "" && runtime.GOOS == "linux" {
				gives += without
			}
			for f, why := range c.want {
				if ok, _ := regexp.MatchString("^("+why+")"+strings.ReplaceAll(gives, "FILE", f)+"$", got[f]); !ok {
					t.Errorf("%s: %q, want %q", f, got[f], why)
				}
				delete(got, f)
			}
			for f, why := range got {
				t.Errorf("%s: %s", f, why)
			}
		})
	}
}

// The linker takes the largest of several variables with -fcommon.
func TestTentativeSizes(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"main.c":  "#ifndef N\n#define N 10\n#endif\nint many[N];\nint more(void);\nint main(void) { return many[1] + more(); }\n",
		"small.c": "int many[5];\nint more(void) { return many[1]; }\n",
	}
	for _, c := range []struct {
		options, later string
		want           map[string]string
	}{
		{"-g", "", map[string]string{}},
		{"-g", "-DN=7", map[string]string{"main.c": "the layout of the program's many isn't what the command for main.c in compile_commands.json gives"}},
		{"", "", map[string]string{"small.c": "the size of the program's many, 40 bytes, isn't what the command for small.c in compile_commands.json gives, and hcc can't tell whether the program has small.c at all"}},
	} {
		if c.options == "" && runtime.GOOS == "darwin" {
			continue // its files don't have the sizes
		}
		o := append(strings.Fields(c.options), "-fcommon", "-x", "c")
		if got := unsureOf(t, files, "", o, nil, strings.Fields(c.later)); !maps.Equal(got, c.want) {
			t.Errorf("%q, then %q: %q", c.options, c.later, got)
		}
	}
}

// built makes a program from C files, and returns what runs the compiler there.
func built(t *testing.T, files map[string]string) (s *Session, dir string, run func(args ...string)) {
	t.Helper()
	dir = t.TempDir()
	cc := cmp.Or(os.Getenv("CC"), "cc")
	run = func(args ...string) {
		t.Helper()
		cmd := exec.Command(cc, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		time.Sleep(2 * coarse)
	}
	db, link := []map[string]any{}, []string{"-o", "app"}
	for name, text := range files {
		write(t, filepath.Join(dir, name), text)
		run("-g", "-c", name, "-o", name+".o")
		link = append(link, name+".o")
		db = append(db, map[string]any{"directory": dir, "file": name, "arguments": []string{cc, "-g", "-c", name, "-o", name + ".o"}})
	}
	b, _ := json.Marshal(db)
	write(t, filepath.Join(dir, "compile_commands.json"), string(b))
	run(link...)
	s, err := Prepare(context.Background(), filepath.Join(dir, "compile_commands.json"), filepath.Join(dir, "app"), Settings{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	return s, dir, run
}

// A save may come right after the program was built again, before hcc has compared
// what it compiled earlier.
func TestSavedBeforeCompared(t *testing.T) {
	t.Parallel()
	// On arm64, gcc's code for this isn't what hcc's own compile gives.
	const next = "int next(int *n) { return __atomic_fetch_add(n, 8, 5); }\n"
	s, dir, run := built(t, map[string]string{"main.c": "int next(int *);\nint main(void) { int n = 0; return next(&n); }\n", "next.c": next})
	write(t, filepath.Join(dir, "main.c"), "int next(int *);\nint main(void) { int n = 1; return next(&n); }\n")
	run("-g", "-c", "main.c", "-o", "main.c.o")
	run("-g", "-c", "next.c", "-o", "next.c.o")
	run("-o", "app", "main.c.o", "next.c.o")
	if n, err := s.Read(t.Context(), filepath.Join(dir, "compile_commands.json"), filepath.Join(dir, "app")); n != 1 || err != nil {
		t.Fatalf("%d files to compile, %v", n, err)
	}
	s.use()
	u := s.disk.in[slices.IndexFunc(s.disk.in, func(e *member) bool { return filepath.Base(e.Source) == "next.c" })].of
	was := func() compiled {
		c, err := s.compileAsBuilt(t.Context(), s.textsOf(s.exe, u), u, u.last)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	before := was()
	write(t, filepath.Join(dir, "next.c"), strings.Replace(next, "8", "4", 1))
	alike(t, "next.c", before, was())
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	if got := s.Unsure(); len(got) > 0 {
		t.Errorf("got %q", got)
	}
}

// After a build, only what it compiled is compared again.
func TestComparedOnce(t *testing.T) {
	t.Parallel()
	s, dir, run := built(t, map[string]string{"main.c": "int two(void);\nint main(void) { return two(); }\n", "two.c": "#ifndef N\n#define N 2\n#endif\nint two(void) { return N; }\n"})
	again := func(want ...string) {
		t.Helper()
		d, err := openDisk(filepath.Join(dir, "app"))
		if err != nil {
			t.Fatal(err)
		}
		var looked []string
		for _, e := range s.disk.in {
			_, known := s.proved.Load(provedKey{e.of, d.path})
			if was, _ := s.proved.Load(provedKey{e.of, d.path}); !known || was != (proved{e.of.last.file, at(e.Made())}) {
				looked = append(looked, filepath.Base(e.Source))
			}
			f, err := s.proves(t.Context(), nil, d.proof, e, e.of.last)
			if err != nil {
				t.Fatal(err)
			}
			if (f.why != "") != slices.Contains(want, filepath.Base(e.Source)) {
				t.Errorf("%s: %q", e.Source, f.why)
			}
		}
		if !slices.Equal(looked, want) {
			t.Errorf("compared %q, want %q", looked, want)
		}
	}
	again()
	run("-o", "app", "main.c.o", "two.c.o")
	again()
	run("-g", "-DN=3", "-c", "two.c", "-o", "two.c.o")
	run("-o", "app", "main.c.o", "two.c.o")
	again("two.c")
}

func TestMisfits(t *testing.T) {
	t.Parallel()
	is := layout.Types{layout.Compiler: "1", "S": "size 8; T/<nil> a @0 bits <nil>@<nil>", "R": "size 8; T/<nil> a @0 bits <nil>@<nil>", "P": "size <nil>", "variable v": "void", "variable w": "T/<nil>",
		"variable x": "?", "std::A": "size 4; old/4 a @0 bits <nil>@<nil>", "Same": "size 4",
		"variable f::n": "int/4\tf(int)\nfloat/4\tf(char)", "variable f::m": "int/4\tf(int)\nvoid\tf(char)"}
	now := layout.Types{layout.Compiler: "2", "S": "size 8; T/8 a @0 bits <nil>@<nil>", "R": "size 16; T/8 a @8 bits <nil>@<nil>", "P": "size 8; int/4 a @0 bits <nil>@<nil>", "variable v": "int/4", "variable w": "T/8",
		"variable x": "int/4", "std::A": "size 4; new/4 a @0 bits <nil>@<nil>", "Same": "size 4", "More": "size 1",
		"variable f::n": "float/4\tf(char)\nlong/8\tf(int)", "variable f::m": "int/4\tf(int)\nfloat/4\tf(char)"}
	if got := misfits(is, now); !slices.Equal(got, []string{"R", "f::n"}) {
		t.Errorf("got %q", got)
	}
	now[layout.Compiler] = "1"
	if got := misfits(is, now); !slices.Equal(got, []string{"R", "std::A", "f::n"}) {
		t.Errorf("with the same compiler: got %q", got)
	}
}

func TestUndescribed(t *testing.T) {
	t.Parallel()
	const none = " @0 bits <nil>@<nil>"
	for _, c := range []struct {
		is, now string
		want    bool
	}{
		{"size <nil>", "size 8; int/4 a" + none, true},
		{"size 8; T/<nil> a" + none, "size 8; T/4 a" + none, true},
		{"size 8; T/<nil> a" + none, "size 8; T/<nil> a" + none, true},
		{"size 8; T/<nil> a" + none, "size 16; T/4 a" + none, false},
		{"size 8; T/<nil> a" + none, "size 8; U/4 a" + none, false},
		{"size 8; T/<nil>[2]", "size 8; T/4[2]", true},
		{"size 8; int/4 a" + none, "size 8; int/8 a" + none, false},
	} {
		if got := undescribed(c.is, c.now); got != c.want {
			t.Errorf("%q, then %q: %v", c.is, c.now, got)
		}
	}
}

// The text that a file was built from may only be in a replica by then, and
// main looks different because of hotcraft's options.
func TestEditedBeforeCompared(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cc := cmp.Or(os.Getenv("CXX"), "c++")
	program, err := os.ReadFile("../../e2e/testdata/crash/main.cpp")
	if err != nil {
		t.Fatal(err)
	}
	text := string(program)
	file := filepath.Join(dir, "main.cpp")
	write(t, file, text)
	for _, args := range [][]string{{"-std=c++17", "-g", "-c", "main.cpp", "-o", "main.o"}, {"main.o", "-o", "app", "-pthread"}} {
		cmd := exec.Command(cc, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	b, _ := json.Marshal([]map[string]any{{"directory": dir, "file": "main.cpp", "arguments": []string{cc, "-std=c++17", "-g", "-c", "main.cpp", "-o", "main.o"}}})
	write(t, filepath.Join(dir, "compile_commands.json"), string(b))
	s, err := Prepare(context.Background(), filepath.Join(dir, "compile_commands.json"), filepath.Join(dir, "app"), Settings{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	time.Sleep(2 * coarse)
	write(t, file, strings.Replace(text, "return a / b", "return b / a", 1))
	of := s.basis
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	if u := s.exe.prog.Unsure[file]; u != nil {
		t.Error(u.Why)
	}
	if of.replicas == nil {
		t.Error("compiled in place")
	}
}
