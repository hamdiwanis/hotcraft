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
