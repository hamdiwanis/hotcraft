package image

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSharedSource(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"twice.c": "static int twice(int x) { return 2 * x; }\nint NAME(int x) { return twice(x); }\n", "a.h": "static int plus(int x) { return x + 1; }\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	build(t, dir, "#include \"a.h\"\nint a(int x) { return plus(x); }\n", "-O0", "-g", "-fPIC", "-c", "-o", "a.o", "a.c")
	build(t, dir, "", "-O0", "-g", "-fPIC", "-DNAME=one", "-c", "-o", "one.o", "twice.c")
	build(t, dir, "", "-shared", "-o", "once.so", "a.o", "one.o")
	build(t, dir, "#define NAME two\n#define OTHER \"twice.c\"\n#include OTHER\n", "-O0", "-g", "-fPIC", "-c", "-o", "two.o", "a.c")
	build(t, dir, "", "-shared", "-o", "again.so", "two.o", "one.o")
	for _, c := range []struct {
		lib, src string
		want     bool
	}{{"once.so", "twice.c", false}, {"again.so", "twice.c", true}, {"again.so", "a.c", false}} {
		im, err := Open(filepath.Join(dir, c.lib))
		if err != nil {
			t.Fatal(err)
		}
		if im.Shared(filepath.Join(dir, c.src)) != c.want {
			t.Errorf("%s in %s: %v", c.src, c.lib, !c.want)
		}
		if !im.Describes(filepath.Join(dir, c.src)) || im.Describes(filepath.Join(dir, "missing", c.src)) {
			t.Errorf("%s has %s, and nothing of another one", c.lib, c.src)
		}
	}
}

// A program doesn't say what a file without debug information is, nor does its
// object file say anything about it once it's another one.
func TestSourcesUnknown(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("in an ELF program, each file has a name")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "a.c")
	build(t, dir, "int bare(void) { return 1; }\n", "-c", "-o", "bare.o", "a.c")
	build(t, dir, "static int n; __attribute__((constructor)) static void count(void) { n++; }\n", "-c", "-o", "local.o", "a.c")
	build(t, dir, "int levels[] = {1, 2};\n", "-c", "-o", "data.o", "a.c")
	build(t, dir, "int a(void) { return 1; }\n", "-g", "-c", "-o", "a.o", "a.c")
	build(t, dir, "", "-shared", "-o", "all.so", "a.o")
	for _, o := range []string{"bare", "local", "data"} {
		build(t, dir, "", "-shared", "-o", o+".so", "a.o", o+".o")
	}
	for lib, named := range map[string]bool{"all.so": true, "bare.so": false, "local.so": false, "data.so": false} {
		im, err := Open(filepath.Join(dir, lib))
		if err != nil {
			t.Fatal(err)
		}
		if im.Named() != named || !im.Describes(src) || im.Shared(src) {
			t.Errorf("%s: named %v, describes %v, shared %v", lib, im.Named(), im.Describes(src), im.Shared(src))
		}
		if _, part := im.Find(filepath.Join(dir, "other.c")); part == named {
			t.Errorf("%s: other.c may be in it: %v", lib, part)
		}
	}
	im, err := Open(filepath.Join(dir, "all.so"))
	if err != nil {
		t.Fatal(err)
	}
	build(t, dir, "int a(void) { return 2; }\n", "-g", "-c", "-o", "a.o", "a.c")
	if !im.Shared(src) {
		t.Error("another object file says what the program was built from")
	}
}
