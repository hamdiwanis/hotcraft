package layout

import (
	"cmp"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const source = `
struct Hero { int x; FIELD };
struct Game { Hero *hero; };
namespace a { struct Dot { int x; }; }
namespace b { struct Dot { int x, y; }; }
typedef struct { int q; MORE } Plain;
template <class T> struct Box { T it; };
namespace far { struct Key { int k; virtual int key(); }; }

Hero hero;
static Hero heroes[2] = {{1}};
Game game;
struct Holder { DOTS::Dot *dot; } holder;
Plain plain;
Box<Hero> box;
far::Key key;
thread_local Hero mine;
static __attribute__((used)) Hero *hotcraft_carries_12;
Hero *local() { static Hero h; return &h + heroes[1].x + plain.q + mine.x; }
`

func TestTypes(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	compilers := map[string][]string{"here": {cxx}}
	if _, err := exec.LookPath("clang"); err == nil {
		compilers["macos"] = []string{"clang", "-target", "arm64-apple-macos13"}
		compilers["linux"] = []string{"clang", "-target", "x86_64-linux-gnu", "-gdwarf-5"}
		compilers["linux-arm64"] = []string{"clang", "-target", "aarch64-linux-gnu"}
	}
	for name, c := range compilers {
		t.Run(name, func(t *testing.T) {
			read := func(options ...string) Types {
				dir := t.TempDir()
				in, out := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
				if err := os.WriteFile(in, []byte(source), 0o644); err != nil {
					t.Fatal(err)
				}
				args := slices.Concat(c[1:], []string{"-std=c++11", "-DFIELD=", "-DMORE=", "-DDOTS=a", "-g", "-c", in, "-o", out}, options)
				if b, err := exec.Command(c[0], args...).CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, b)
				}
				types, _, err := Read(out, os.ReadFile)
				if err != nil {
					t.Fatal(err)
				}
				return types
			}
			first := read()
			objects := map[string]string{}
			for n, of := range first {
				if n, ok := strings.CutPrefix(n, "object "); ok {
					if name == "macos" || name == "here" && runtime.GOOS == "darwin" {
						n = strings.TrimPrefix(n, "_")
					}
					objects[n] = of
				}
			}
			for n, of := range map[string]string{
				"hero": "Hero", "_ZL6heroes": "Hero", "game": "Game", "plain": "Plain", "box": "Box<Hero>",
				"key": "far::Key", "?mine": "Hero", "_ZZ5localvE1h": "Hero",
			} {
				if objects[n] != of {
					t.Errorf("%s is an object of %q, want %q", n, objects[n], of)
				}
			}
			if _, ok := first["carries Hero"]; !ok {
				t.Error("no declaration for Hero")
			}
			for _, c := range []struct{ option, want string }{{"-DFIELD=int y;", "Box<Hero> Hero"}, {"-DMORE=int r;", "Plain"}, {"-DDOTS=b", "Holder"}} {
				got := Changed(first, read("-U"+c.option[2:strings.Index(c.option, "=")], c.option))
				slices.Sort(got)
				if strings.Join(got, " ") != c.want {
					t.Errorf("with %s, %q changed, want %q", c.option, got, c.want)
				}
			}
		})
	}
}

func TestEmptySource(t *testing.T) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	dir := t.TempDir()
	for text, empty := range map[string]bool{"#ifdef OTHER\nint f(void) { return 1; }\n#endif\n": true, "struct s { int a; } v;\n": false} {
		src, out := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.o")
		if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if said, err := exec.Command(cc, "-g", "-c", src, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, said)
		}
		if got, _, err := Read(out, os.ReadFile); err != nil || (len(got) == 0) != empty {
			t.Errorf("%q: %v, %v", text, got, err)
		}
	}
}

// The objects are made from testdata/variables.cpp with gcc 13 and clang 18,
// -g -O0 -fPIC -ftls-model=initial-exec. Without the type of a variable, a new
// type would go unnoticed. On arm64, neither compiler says where a
// thread-local is, and gcc describes a namespace's variables in two places.
func TestVariables(t *testing.T) {
	want := Types{"variable calls": "int/4", "variable deep::own": "long/8", "variable deep::plain": "int/4", "variable Box::size": "float/4", "variable f::n": "char/1\t_Z1fv"}
	for _, f := range []string{"arm64-gcc", "arm64-clang", "x86-gcc", "x86-clang"} {
		types, _, err := Read("testdata/"+f+".elf", os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		got := Types{}
		for n, l := range types {
			if strings.HasPrefix(n, "variable ") {
				got[n] = strings.Replace(l, "long int", "long", 1)
			}
		}
		if !maps.Equal(got, want) {
			t.Errorf("%s: %v, want %v", f, got, want)
		}
	}
}

// The length of a constant array says nothing about memory that stays.
func TestTables(t *testing.T) {
	if runtime.GOOS == "linux" && runtime.GOARCH != "amd64" {
		t.Skip("the linker can't tell the sizes of variables there")
	}
	read := func(text string) Types {
		dir := t.TempDir()
		src, out := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.o")
		if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if said, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-g", "-c", src, "-o", out).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, said)
		}
		types, _, err := Read(out, os.ReadFile)
		if err != nil {
			t.Fatal(err)
		}
		return types
	}
	const more = "typedef int row[2]; typedef const int fixed; typedef int three[3]; typedef int four[4];\n"
	for _, c := range []struct {
		old, new string
		differs  bool
	}{
		{"const int t[] = {1, 2, 3};", "const int t[] = {1, 2, 3, 4};", false},
		{"const int t[][2] = {{1, 2}};", "const int t[][2] = {{1, 2}, {3, 4}};", false},
		{"const int t[][2] = {{1, 2}};", "const int t[][3] = {{1, 2}};", true},
		{"const row t[] = {{1, 2}};", "const row t[] = {{1, 2}, {3, 4}};", false},
		{"fixed t[] = {1};", "fixed t[] = {1, 2};", false},
		{"const three t = {1};", "const four t = {1};", false},
		{"const char *const t[] = {\"a\"};", "const char *const t[] = {\"a\", \"b\"};", false},
		{"const int t[] = {1, 2};", "const short t[] = {1, 2, 3, 4};", true},
		{"const int t[] = {1};", "const int t = 1;", true},
		{"const char *t[] = {\"a\"};", "const char *t[] = {\"a\", \"b\"};", true},
		{"int t[] = {1, 2, 3};", "int t[] = {1, 2, 3, 4};", true},
		{"const int t[] = {1, 2};", "int t[] = {1, 2};", true},
	} {
		if got := Changed(read(more+c.old), read(more+c.new)); (len(got) > 0) != c.differs {
			t.Errorf("%s -> %s: %q", c.old, c.new, got)
		}
	}
}

func TestAfter(t *testing.T) {
	old := Types{"S": "size 4", "T": "size 8", "variable n": "int/4", "object n": "S", "carries S": ""}
	new := Types{"T": "size 16"}
	want := Types{"S": "size 4", "T": "size 16", "variable n": "int/4"}
	if got := After(old, new); !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if len(new) != 1 {
		t.Errorf("changed its argument: %v", new)
	}
	const some = "an (unnamed struct)"
	if got := After(Types{some: "a\nb", "Box<(lambda)>": "a\nb"}, Types{some: "a", "Box<(lambda)>": "a"}); got[some] != "a\nb" || got["Box<(lambda)>"] != "a" {
		t.Errorf("unnamed types: %q", got)
	}
}

func TestVersion(t *testing.T) {
	for producer, want := range map[string]string{
		"GNU C++17 13.3.0 -mtune=generic -march=x86-64 -g": "13.3.0",
		"GNU C17 13.3.0 -g":                              "13.3.0",
		"GNU AS 2.42":                                    "2.42",
		"Ubuntu clang version 18.1.3 (1ubuntu1)":         "Ubuntu clang version 18.1.3 (1ubuntu1)",
		"Apple clang version 17.0.0 (clang-1700.0.13.5)": "Apple clang version 17.0.0 (clang-1700.0.13.5)",
		"clang version 21.1.0 -g -O2 -c a.c":             "clang version 21.1.0",
	} {
		if got := version(producer); got != want {
			t.Errorf("%q: %q, want %q", producer, got, want)
		}
	}
}
