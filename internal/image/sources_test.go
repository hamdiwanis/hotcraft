package image

import (
	"os"
	"path/filepath"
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
	build(t, dir, "#define NAME two\n#define OTHER \"twice.c\"\n#include OTHER\n", "-O0", "-g", "-fPIC", "-c", "-o", "a.o", "a.c")
	build(t, dir, "", "-shared", "-o", "again.so", "a.o", "one.o")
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
