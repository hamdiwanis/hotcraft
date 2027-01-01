package obj

import (
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDriver(t *testing.T) {
	for _, c := range []struct{ code, want string }{
		{"554889e5 e8f7ffffff e8f1000000 5dc3", "[5>0 10>255]"},
		{"f30f1efa 50 e800000000 58c3", "[6>10]"},
		{"50 e800000000 58 e901000000", "[2>6 8>13]"},
		{"eb02", "[1>4]"},
		{"50 803d0000000000 0f8511000000 c6050000000001 e8f7ffffff e8f1000000 58c3", "[22>17 27>272]"},
		{"50 803d0000000000 7511 c6050000000001 e8f7ffffff 58c3", "[]"},
		{"554889e5 803d0000000000 750c c6050000000001 e8f7ffffff 5dc3", "[21>16]"},
		{"554889e5 803d0000000000 7507 c6050000000001 5dc3", "[]"},
		{"554889e5 803d0000000000 750e c6050000000001 e8f7ffffff 5dc3", "[]"},
		{"50 803d0000000000 0f850c000000 c6050000000001 e8f7ffffff e8f1000000 58c3", "[]"},
		{"554889e5 803d0000000000 750c c6050000000001 e8f7ff", "[]"},
		{"554889e5 803d0000000000 750c c605", "[]"},
		{"554889e5 e800000000 31c0 5dc3", "[]"},
		{"554889e5 e800000000 c3", "[]"},
	} {
		b, err := hex.DecodeString(strings.ReplaceAll(c.code, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range driver(b, 0) {
			got = append(got, fmt.Sprintf("%d>%d", r.Off, r.Sym.Off))
		}
		if s := fmt.Sprint(got); s != c.want {
			t.Errorf("%s: %s, want %s", c.code, s, c.want)
		}
	}
}

func TestDriverARM(t *testing.T) {
	const push, frame, pop, ret, sign, check, target = "fd7bbfa9", "fd030091", "fd7bc1a8", "c0035fd6", "3f2303d5", "bf2303d5", "5f2403d5"
	for _, c := range []struct{ code, want string }{
		{push + frame + "feffff97 3f000094" + pop + ret, "[8>0 12>264]"},
		{sign + push + frame + "00000094" + pop + check + ret, "[12>12]"},
		{target + push + "00000094" + pop + "01000014", "[8>8 16>20]"},
		{"02000014", "[0>8]"},
		{ret, "[]"},
		{push + frame + "00000094 1f2003d5" + pop + ret, "[]"},
		{push + frame + "00000094" + ret, "[]"},
		{sign + push + frame + "00000094" + pop + ret, "[]"},
		{push + frame + "00000094" + pop, "[]"},
		{push + frame + "000000", "[]"},
		{push + frame + "08000090 08014039 08010035 01000014 28008052 09000090 28010039 e9ffff97 ef000094 01000014" + pop + ret, "[36>-56 40>996]"},
		{push + frame + "08000090 09014039 89000035 29008052 09010039 00000094" + pop + ret, "[28>28]"},
		{push + frame + "08000090 09014039 c9000035 29008052 09010039 00000094" + pop + ret, "[]"},
		{push + frame + "08000090 09014039 89000035 49008052 09010039 00000094" + pop + ret, "[]"},
	} {
		b, err := hex.DecodeString(strings.ReplaceAll(c.code, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range driverARM(b, 0) {
			got = append(got, fmt.Sprintf("%d>%d", r.Off, int64(r.Sym.Off)))
		}
		if s := fmt.Sprint(got); s != c.want {
			t.Errorf("%s: %s, want %s", c.code, s, c.want)
		}
	}
}

// TestStarts adds a global before others. With clang, what sets those up
// stays the same.
func TestStarts(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	const src = "struct D { D(int); ~D(); int v; };\nstatic D a(1);\n%sstatic D b[2] = {2, 3};\nint use() { static D c[2] = {a, 4}; return b[1].v + c[1].v; }\n"
	read := func(add, opt string) (f *File, keys []string) {
		t.Helper()
		dir := t.TempDir()
		in, out := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
		if err := os.WriteFile(in, []byte(fmt.Sprintf(src, add)), 0o600); err != nil {
			t.Fatal(err)
		}
		args := []string{opt, "-fno-inline", "-ffunction-sections", "-fdata-sections", "-c", in, "-o", out}
		if runtime.GOOS == "linux" {
			args = append(args, "-fPIC")
		}
		if b, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		f, err := Open(out)
		if err != nil {
			t.Fatal(err)
		}
		fns, ok := f.Starts()
		if !ok {
			t.Fatalf("%s: startup code that can't be told apart", opt)
		}
		for _, a := range fns {
			keys = append(keys, f.StartKey(a))
		}
		return f, keys
	}
	for _, opt := range []string{"-O0", "-O2"} {
		f, was := read("", opt)
		_, is := read("D x(5);\n", opt)
		if f.Merged() {
			if len(was) != 1 || len(is) != 1 || was[0] == is[0] {
				t.Errorf("%s: %q and %q", opt, was, is)
			}
		} else if len(was) != 2 || len(is) != 3 || !slices.Equal(was, []string{is[0], is[2]}) {
			t.Errorf("%s: %q and %q", opt, was, is)
		}
		for _, a := range f.Atoms {
			for _, r := range a.Relocs {
				if t0 := r.Sym.Atom; t0 != nil && a.Kind == Text && t0.Kind == Text && t0.Name() == "" {
					t.Errorf("%s: %s refers to code without a name", opt, a.Name())
				}
			}
		}
	}
}

func TestEmptyModule(t *testing.T) {
	for _, c := range []struct {
		name, code string
		want       bool
	}{
		{"_ZGIW1m", "c3", true},
		{"_ZGIW1m", "f30f1efac3", true},
		{"_ZGIW1m", "554889e55dc3", true},
		{"__ZGIW1m", "c0035fd6", true},
		{"_ZGIW1m", "31c0c3", false},
		{"_ZGIW1m", "", false},
		{"_ZGIW1m", "e8000000 00c3", false},
		{"_Z5startv", "c3", false},
	} {
		b, err := hex.DecodeString(strings.ReplaceAll(c.code, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		if got := empty(&Atom{Kind: Text, Data: b, Names: []*Sym{{Name: c.name}}}); got != c.want {
			t.Errorf("%s with %q: %v", c.name, c.code, got)
		}
	}
}

func TestModuleStarts(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(cxx, append([]string{"-std=c++20", "-fno-inline", "-ffunction-sections", "-fdata-sections"}, args...)...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
	}
	b, err := exec.Command(cxx, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	clang := strings.Contains(string(b), "clang")
	var module []string
	if strings.Contains(string(b), "Apple clang") {
		module = []string{"-fcxx-modules"}
	}
	starts := func(source, text string) (names, keys []string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, source), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		switch {
		case !clang:
			run("-fmodules-ts", "-x", "c++", "-c", source, "-o", "a.o")
		case source == "m.cppm":
			run(append(module, "-x", "c++-module", "--precompile", source, "-o", "m.pcm")...)
			run(append(module, "-x", "c++-module", "-c", source, "-o", "a.o")...)
		default:
			run(append(module, "-fmodule-file=m=m.pcm", "-c", source, "-o", "a.o")...)
		}
		f, err := Open(filepath.Join(dir, "a.o"))
		if err != nil {
			t.Fatal(err)
		}
		fns, ok := f.Starts()
		if !ok {
			t.Fatal("startup code that can't be told apart")
		}
		for _, a := range fns {
			names, keys = append(names, a.Name()), append(keys, f.StartKey(a))
		}
		return names, keys
	}
	const (
		m    = "export module m;\nstatic int start() { return 1; }\n%sexport int f() { return start(); }\n"
		user = "import m;\nstatic int own = f();\nint main() { return own; }\n"
	)
	names, _ := starts("m.cppm", fmt.Sprintf(m, "static int one = start();\n"))
	more, _ := starts("m.cppm", fmt.Sprintf(m, "static int one = start();\nstatic int two = start();\n"))
	if len(names) != 1 || len(more) != map[bool]int{true: 2, false: 1}[clang] {
		t.Errorf("%q and %q", names, more)
	}
	if names, _ := starts("user.cpp", "import m;\nint main() { return f(); }\n"); len(names) != 0 {
		t.Errorf("an import runs %q", names)
	}
	_, with := starts("user.cpp", user)
	if names, _ := starts("m.cppm", fmt.Sprintf(m, "")); len(names) != 0 {
		t.Errorf("a module with nothing to set up runs %q", names)
	}
	if _, without := starts("user.cpp", user); len(with) != 1 || !slices.Equal(with, without) {
		t.Errorf("a global has the key %q with a module that is set up, and %q without", with, without)
	}
}
