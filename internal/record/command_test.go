package record

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProducts(t *testing.T) {
	for line, want := range map[string]string{
		// What is made <- sources (their command) + files that are linked in.
		"gcc -g -MMD -MP -MF .deps/a.d -c a.c -o a.o":                     "/b/a.o <- /b/a.c (/bin/gcc -g -c a.c -o a.o)",
		"clang++ -c ../s/a.cc":                                            "/b/a.o <- /s/a.cc (/bin/clang++ -c ../s/a.cc -o a.o)",
		"x86_64-linux-gnu-g++-13 -ox/a.o -c -Iinc -I inc a.C":             "/b/x/a.o <- /b/a.C (/bin/x86_64-linux-gnu-g++-13 -Iinc -I inc -c a.C -o x/a.o)",
		"cc -c a.c b.c -DX":                                               "/b/a.o <- /b/a.c (/bin/cc -DX -c a.c -o a.o); /b/b.o <- /b/b.c (/bin/cc -DX -c b.c -o b.o)",
		"cc -O0 -Wp,-MMD,x.d -MTx -save-temps -c a.c":                     "/b/a.o <- /b/a.c (/bin/cc -O0 -c a.c -o a.o)",
		"cc -Wp,-DX=1,-MMD,x.d,-DY -MT b.c -MJx -da -c a.c":               "/b/a.o <- /b/a.c (/bin/cc -Xpreprocessor -DX=1 -Xpreprocessor -DY -c a.c -o a.o)",
		"cc -g a.c b.c x.o -Ll -L m -lz -Wl,-rpath,x,y.a -shared -o l.so": "/b/l.so <- /b/a.c (/bin/cc -g -c a.c), /b/b.c (/bin/cc -g -c b.c) + /b/x.o /b/y.a /b/l/libz.a /b/l/libz.so /b/l/libz.dylib /b/m/libz.a /b/m/libz.so /b/m/libz.dylib shared",
		"cc a.c":                                  "/b/a.out <- /b/a.c (/bin/cc -c a.c)",
		"cc a.o -o prog":                          "/b/prog <-  + /b/a.o",
		"c++ -x c++ a.inc -x none b.o -o p":       "/b/p <- /b/a.inc (/bin/c++ -x c++ -c a.inc) + /b/b.o",
		"cc -xc -c a.txt -o a.o":                  "/b/a.o <- /b/a.txt (/bin/cc -x c -c a.txt -o a.o)",
		"cc -include b.c -D c.c -c a.c":           "/b/a.o <- /b/a.c (/bin/cc -include b.c -D c.c -c a.c -o a.o)",
		"cc --new-option value -c a.c":            "/b/a.o <- /b/a.c (/bin/cc --new-option value -c a.c -o a.o)",
		"clang -arch arm64 -framework X a.c -o p": "/b/p <- /b/a.c (/bin/clang -arch arm64 -c a.c)",
		"ccache gcc -c a.c -o a.o":                "/b/a.o <- /b/a.c (/bin/ccache gcc -c a.c -o a.o)",
		"ar rcs lib.a a.o b.o":                    "/b/lib.a <-  + /b/a.o /b/b.o",
		"gcc-ar-13 -q lib.a a.o":                  "/b/lib.a <-  + /b/a.o",
		"libtool -static -o lib.a a.o":            "/b/lib.a <-  + /b/a.o",
		"ld -r -m elf_x86_64 -o x.o a.o b.o":      "/b/x.o <-  + /b/a.o /b/b.o",
		"mycc -c a.c -o a.o":                      "/b/a.o <- /b/a.c (/bin/mycc -c a.c -o a.o)",
		"python3 wrap.py -c a.c -o a.o":           "/b/a.o <- /b/a.c (/bin/python3 wrap.py -c a.c -o a.o)",
		"gcc -x c++-header a.hxx.cxx -o a.gch":    "/b/a.gch <- /b/a.hxx.cxx",
		"clang++ -Ix ../a.hpp":                    "/a.hpp.gch <- /a.hpp",
		"cc --new-option a.h -c a.c":              "/b/a.o <- /b/a.c (/bin/cc --new-option a.h -c a.c -o a.o)",
		"own a.c -o p":                            "/b/p <- /b/a.c (/bin/own -c a.c)",

		"gcc -E a.c -o a.o":                  "",
		"gcc -S a.c":                         "",
		"gcc -MM a.c":                        "",
		"gcc --version":                      "",
		"clang -cc1 -emit-obj -o a.o a.c":    "",
		"clang --analyze a.c":                "",
		"gcc -c a.S -o a.o":                  "",
		"gcc -c -x c /dev/null -o /dev/null": "",
		"mycc a.c -o a.o":                    "",
		"cp -c a.c a.o":                      "",
		"sed -n -o a.c":                      "",
		"ar t lib.a":                         "",
		"clang-tidy -c a.c":                  "",
		"cc1 -quiet a.c -o a.s":              "",
	} {
		args := strings.Fields(line)
		c := &command{path: "/bin/" + args[0], dir: "/b", args: args}
		var made []string
		for _, p := range c.products([]string{"own"}) {
			var from []string
			for _, c := range p.Compiles {
				from = append(from, fmt.Sprintf("%s (%s)", c.Source, strings.Join(c.Args, " ")))
			}
			s := p.path + " <- " + p.Header + strings.Join(from, ", ")
			if len(p.In) > 0 {
				s += " + " + strings.Join(p.In, " ")
			}
			if p.Shared {
				s += " shared"
			}
			made = append(made, s)
		}
		if got := strings.Join(made, "; "); got != want {
			t.Errorf("%s\n got %s\nwant %s", line, got, want)
		}
	}
}

// The first argument can say less than the path, and for a script it is the
// interpreter.
func TestWhichCompiler(t *testing.T) {
	for _, c := range []struct{ path, arg, want string }{
		{"/opt/x/bin/gcc", "gcc", "/opt/x/bin/gcc"},
		{"./bin/gcc", "./bin/gcc", "/b/bin/gcc"},
		{"/opt/x/bin/gcc", "/bin/sh", "/bin/sh"},
	} {
		p := (&command{path: c.path, dir: "/b", args: []string{c.arg, "-c", "a.c", "-o", "a.o"}}).products(nil)
		if len(p) != 1 || p[0].Compiles[0].Args[0] != c.want {
			t.Errorf("%v: %+v", c, p)
		}
	}
}

// A wrapper looks for the compiler in PATH.
func TestPathOfWrapper(t *testing.T) {
	for line, want := range map[string]string{"gcc -c a.c": "CPATH=x", "ccache gcc -c a.c": "CPATH=x PATH=/new"} {
		args := strings.Fields(line)
		p := (&command{path: "/bin/" + args[0], dir: "/b", args: args, env: []string{"PATH=/new", "HOME=/", "CPATH=x"}}).products(nil)
		if len(p) != 1 || strings.Join(p[0].Compiles[0].Env, " ") != want {
			t.Errorf("%s: %+v, want %s", line, p, want)
		}
	}
}

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	flags := filepath.Join(dir, "some flags")
	if err := os.WriteFile(flags, []byte("-DA='b c' \"-DB=\\\"d\\\"\"\n  -I e\\ f @inner"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "inner"), []byte("-O0"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	all := []*command{
		{path: "/bin/cc", dir: dir, args: []string{"cc", "@some flags", "", "-c", "a b.c", "@missing"}, env: []string{"CPATH=x y", "PATH=/bin"}},
		{path: "/bin/true", dir: "/", args: []string{"true"}},
	}
	log := append(all[0].encode(), all[1].encode()...)
	os.Remove(flags)
	got := commands(append(log, all[0].encode()[:20]...))
	if len(got) != 2 || got[1].path != "/bin/true" || got[1].dir != "/" {
		t.Fatalf("%+v", got)
	}
	if !slices.Equal(got[0].env, all[0].env) || got[1].env == nil {
		t.Errorf("variables %q and %q", got[0].env, got[1].env)
	}
	want := []string{"cc", "-DA=b c", `-DB="d"`, "-I", "e f", "-O0", "", "-c", "a b.c", "@missing"}
	if !slices.Equal(got[0].args, want) {
		t.Errorf("got %q\nwant %q", got[0].args, want)
	}
}
