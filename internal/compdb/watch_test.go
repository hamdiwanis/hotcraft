package compdb

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestResponseFiles(t *testing.T) {
	dir := folder(t, map[string]string{
		"build/a.rsp": "-O2 \"-DNAME=a b\"\r\n-o a.o @more/b.rsp\n", "build/more/b.rsp": "-c",
		"build/loop.rsp": "-DX @loop.rsp",
	})
	db := `[{"directory": "DIR/build", "file": "../a.c", "command": "cc @a.rsp @missing.rsp ../a.c"},
		{"directory": "DIR/build", "file": "../b.c", "command": "cc @loop.rsp -c ../b.c"},
		{"directory": "DIR/build", "file": "../low.S", "command": "cc -c ../low.S -o low.o"}]`
	if err := os.WriteFile(filepath.Join(dir, "build/compile_commands.json"), []byte(strings.ReplaceAll(db, "DIR", dir)), 0o644); err != nil {
		t.Fatal(err)
	}
	es, err := Load(filepath.Join(dir, "build"), nil)
	if err != nil || len(es) != 2 {
		t.Fatal(es, err)
	}
	if want := []string{"cc", "-O2", "-DNAME=a b", "-o", "a.o", "-c", "@missing.rsp", "../a.c"}; !slices.Equal(es[0].Args, want) {
		t.Errorf("%q, want %q", es[0].Args, want)
	}
	if es[0].Optimised() != "-O2" || es[0].Object() != filepath.Join(dir, "build/a.o") {
		t.Error("the options in a response file don't count")
	}
	if n := strings.Count(strings.Join(es[1].Args, " "), "-DX"); n < 1 || n > 20 {
		t.Errorf("%d times", n)
	}
	other, err := Others(filepath.Join(dir, "build"))
	if err != nil || len(other) != 1 || other[0].Source != filepath.Join(dir, "low.S") {
		t.Error(other, err)
	}
}

func TestWatch(t *testing.T) {
	e := &Entry{Dir: "/p/build", Source: "/p/src/a.c", Args: strings.Fields("cc -isystem ../vendor -isystem /home/x/boost -idirafter/home/x/last -I/home/x/mine -c ../src/a.c")}
	deps := []string{"/p/src/a.c", "/p/vendor/v.h", "/p/build/_deps/d.h", "/usr/include/stdio.h", "/usr/lib/gcc/x/stddef.h", "/home/x/boost/any.hpp", "/home/x/last/l.h", "/home/x/mine/m.h", "/usr/src/mine.h"}
	want := []string{"/p/src/a.c", "/p/vendor/v.h", "/p/build/_deps/d.h", "/home/x/mine/m.h", "/usr/src/mine.h"}
	if got := e.Watch(deps); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	e = &Entry{Dir: "/opt/p", Source: "/opt/p/a.c", Args: strings.Fields("cc -c a.c")}
	if got := e.Watch([]string{"/opt/p/a.h", "/opt/llvm/x.h"}); !slices.Equal(got, []string{"/opt/p/a.h"}) {
		t.Errorf("%q", got)
	}
}

func TestBinaries(t *testing.T) {
	dir := folder(t, map[string]string{
		"a.c":     "__asm__(\"x: .incbin \\\"one.bin\\\"\\n\");\nINCBIN(Two, \"two.bin\");\nconst char *no = \"three.bin\";\n__asm__(\".incbin \\\"gone.bin\\\"\");\n",
		"one.bin": "1", "data/two.bin": "2", "three.bin": "3",
	})
	e := &Entry{Dir: dir, Source: filepath.Join(dir, "a.c"), Args: strings.Fields("cc -Idata -c a.c")}
	if got, want := e.Binaries(), []string{filepath.Join(dir, "one.bin"), filepath.Join(dir, "data/two.bin")}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
