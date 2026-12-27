package partial

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestSteps(t *testing.T) {
	got := steps("/b", []string{
		"/usr/bin/c++ -g -o a.o -c /s/a.cpp",
		": && /usr/bin/cmake -E rm -f liba.a && /usr/bin/ar qc liba.a a.o sub/b.o && /usr/bin/ranlib liba.a && :",
		"/usr/bin/ar q liba.a c.o",
		": && /usr/bin/c++ -shared -Wl,-soname,libs.so.1 -o lib/libs.so.1.2 s.o && :",
		": && ccache c++ -g t.o -o t -Wl,--dependency-file=t.d -Llib liba.a -lm -ls && cd /b/sub && cp /b/t .",
		"cd /b/gen && ../gen > 'x",
	})
	if len(got) != 3 {
		t.Fatal(got)
	}
	if a := got["/b/liba.a"]; a.kind != archive || !slices.Equal(a.members, []string{"/b/a.o", "/b/sub/b.o", "/b/c.o"}) {
		t.Errorf("%+v", a)
	}
	if s := got["/b/lib/libs.so.1.2"]; s.kind != shared {
		t.Errorf("%+v", s)
	}
	got["/b/lib/libs.so"] = got["/b/lib/libs.so.1.2"]
	want := []input{{text: "c++"}, {text: "-g"}, {path: "/b/t.o"}, {text: "-Llib"}, {path: "/b/liba.a"}, {text: "-lm"}, {path: "/b/lib/libs.so"}}
	if in := got["/b/t"].inputs(got); !slices.Equal(in, want) {
		t.Errorf("%+v", in)
	}
}

func TestWholeArchive(t *testing.T) {
	for _, options := range []string{
		"-Wl,--whole-archive a.a -Wl,--no-whole-archive b.a",
		"-Wl,--whole-archive,a.a,--no-whole-archive b.a",
		"-Wl,--push-state,--whole-archive a.a -Wl,--pop-state b.a",
		"-Wl,-force_load,a.a b.a",
		"-force_load a.a b.a",
	} {
		s := &step{dir: "/", args: append([]string{"c++"}, strings.Fields(options)...)}
		var got []input
		for _, in := range s.inputs(nil) {
			if in.path != "" {
				got = append(got, in)
			}
		}
		if want := []input{{path: "/a.a", whole: true}, {path: "/b.a"}}; !slices.Equal(got, want) {
			t.Errorf("%s: %+v", options, got)
		}
	}
}

func TestIdentifiers(t *testing.T) {
	for in, want := range map[string]string{
		"open_file":              "open_file",
		"_Z3fooRK3Bar":           "foo",
		"_ZN3Foo3barEi":          "Foo bar",
		"_ZNK3Foo3barEv":         "Foo bar",
		"_ZN3FooC1ERKS_":         "Foo",
		"_ZTV3Foo":               "Foo",
		"_ZTIN2ns3FooE":          "ns Foo",
		"_ZN3FooIiE3getEv":       "Foo",
		"_ZplRK3VecS1_":          "Vec",
		"_ZN2ns3VecplERKS0_":     "ns Vec",
		"_ZGVZN3Foo3getEvE4what": "Foo get",
	} {
		if runtime.GOOS == "darwin" {
			in = "_" + in
		}
		if got := strings.Join(identifiers(in), " "); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func cxx() string {
	if c := os.Getenv("CXX"); c != "" {
		return c
	}
	return "c++"
}

func compile(t *testing.T, options []string, sources ...string) []*object {
	t.Helper()
	dir := t.TempDir()
	var out []*object
	for _, s := range sources {
		name, text, _ := strings.Cut(s, ": ")
		base, lazy := strings.CutSuffix(name, ".lib")
		o := &object{path: filepath.Join(dir, name+".o"), source: filepath.Join(dir, base+".cpp"), lazy: lazy}
		if err := os.MkdirAll(filepath.Dir(o.source), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(o.source, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(cxx(), append(options, "-std=c++17", "-g", "-c", o.source, "-o", o.path)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, b)
		}
		o.look()
		out = append(out, o)
	}
	return out
}

func names(objects []*object) string {
	var out []string
	for _, o := range objects {
		out = append(out, strings.TrimSuffix(filepath.Base(o.path), ".o"))
	}
	return strings.Join(out, " ")
}

func TestPlan(t *testing.T) { testPlan(t, runtime.GOOS == "darwin") }

// Clang can make the object files of a Mac on Linux too, without headers.
func TestPlanMac(t *testing.T) {
	if runtime.GOOS == "darwin" || !strings.Contains(cxx(), "clang") {
		t.Skip("not clang on Linux")
	}
	testPlan(t, true, "-target", "arm64-apple-macosx13")
}

func testPlan(t *testing.T, mac bool, options ...string) {
	const registry = "struct Registry { int n; Registry() : n(0) {} static Registry &get() { static Registry r; return r; } }; struct Add { Add(int n) { Registry::get().n += n; } };\n"
	const framework = "struct Case { Case(const char *, void (*)()); };\n#define TEST(n) static void n(); static Case case_##n(#n, n); static void n()\n"
	section, list := `"list"`, "extern int __start_list, __stop_list;\n"
	if mac {
		section, list = `"__DATA,list"`, "extern int __start_list __asm(\"section$start$__DATA$list\"), __stop_list __asm(\"section$end$__DATA$list\");\n"
	}
	for name, c := range map[string]struct {
		files       []string
		need, tests string
	}{
		"from library to library": {[]string{
			"test: int a(); int main() { return a(); }",
			"a.lib: int b(); int a() { return b(); }",
			"unused.lib: int b(); int unused() { return b(); }",
			"b.lib: int b() { return 0; }",
		}, "test a.lib b.lib", ""},
		"the first definition counts": {[]string{
			"test: int a(); int main() { return a(); }",
			"one.lib: int a() { return 1; }",
			"two.lib: int a() { return 2; } int other() { return 2; }",
		}, "test one.lib", ""},
		"files of the program come before libraries": {[]string{
			"test: int a(); int main() { return a(); }",
			"one.lib: int a() { return 1; }",
			"two: int a() { return 2; }",
		}, "test two", ""},
		"a weak function is replaced, but not from a library": {[]string{
			"test: __attribute__((weak)) int a() { return 1; } __attribute__((weak)) int b() { return 1; } int main() { return a() + b(); }",
			"a: int a() { return 2; }",
			"b.lib: int b() { return 2; }",
		}, "test a", ""},
		"a weak use needs no file": {[]string{
			"test: __attribute__((weak)) int a(); int main() { return a ? a() : 0; }",
			"a.lib: int a() { return 1; }",
		}, "test", ""},
		"new and malloc are for the whole program": {[]string{
			"test: int main() {}",
			"new: #include <cstdlib>\nvoid *operator new(std::size_t n) { return std::malloc(n + 1); }",
			"c: extern \"C\" void *malloc(unsigned long) { return 0; }",
			"plain: void *mallocs() { return 0; }",
		}, "test new c", ""},
		"other tests are left out": {[]string{
			"test: " + framework + "TEST(one) {}",
			"main: " + framework + "Case::Case(const char *, void (*)()) {} int main() {}",
			"other: " + framework + "int far(); TEST(two) { far(); }",
			"far.lib: int far() { return 0; }",
		}, "test main", "other"},
		"a test that sets up more isn't": {[]string{
			"test: " + framework + "TEST(one) {}",
			"main: " + framework + "Case::Case(const char *, void (*)()) {} int main() {} int setup() { return 1; }",
			"other: " + framework + "int setup(); static int done = setup(); TEST(two) {}",
		}, "test main other", ""},
		"a file elsewhere that registers something isn't a test": {[]string{
			"test: " + framework + "TEST(one) {}",
			"main: " + framework + "Case::Case(const char *, void (*)()) {} int main() {}",
			"src/plugin: " + framework + "TEST(two) {}",
			"src/plain: int plain() { return 0; }",
		}, "test main plugin", ""},
		"a framework that is known needs no folder of its own": {[]string{
			"test: int main() {}",
			"src/other: namespace testing { struct Test { Test(); }; } static testing::Test t;",
		}, "test", "other"},
		"startup code that only sets up its own data": {[]string{
			"test: int main() {}",
			"text: #include <iostream>\n#include <map>\n#include <string>\n#include <vector>\nstatic std::string s = \"a text that is too long to be stored inside\"; static std::vector<std::string> v = {s, s}; static std::map<std::string, int> m = {{s, 1}}; int text() { return v.size() + m.size(); }",
		}, "test", ""},
		"startup code that prints": {[]string{
			"test: int main() {}",
			"text: #include <iostream>\nstatic int x = (std::cout << \"loading\", 1);",
		}, "test text", ""},
		"startup code that calls through functions of its own": {[]string{
			"test: int main() {} int on;",
			"plugin: extern int on; static int two() { return ++on; } static int one() { return two(); } static int x = one();",
		}, "test plugin", ""},
		"startup code that calls through a pointer": {[]string{
			"test: int main() {}",
			"plugin: extern \"C\" int puts(const char *); static int one() { return puts(\"one\"); } static int (*volatile p)() = one; static int x = p();",
			"virtual: extern \"C\" int puts(const char *); struct A { virtual int f() = 0; }; struct B : A { int f() override { return puts(\"two\"); } }; static A *a = new B; static int x = a->f();",
			"plain: static int one() { return 1; } int (*p)() = one;",
		}, "test plugin virtual", ""},
		"startup code that deletes": {[]string{
			"test: int main() {}",
			"owner: #include <functional>\n#include <memory>\n#include <vector>\nstatic std::vector<std::function<int()>> v = {[] { return 1; }}; static auto p = std::make_shared<int>(1); int f() { return v[0]() + *p; }",
		}, "test", ""},
		"a registry in a header": {[]string{
			"test: " + registry + "int main() { return Registry::get().n; }",
			"plugin: " + registry + "static Add add(1);",
		}, "test plugin", ""},
		"a registry that the test doesn't use": {[]string{
			"test: int main() {}",
			"one: " + registry + "static Add add(1);",
			"two: " + registry + "static Add add(1);",
		}, "test", ""},
		"a function that runs at startup": {[]string{
			"test: int main() {}",
			"plugin: extern \"C\" int setenv(const char *, const char *, int); __attribute__((constructor)) static void f() { setenv(\"A\", \"b\", 1); }",
		}, "test plugin", ""},
		"code that runs at the end": {[]string{
			"test: int main() {}",
			"last: extern \"C\" int puts(const char *); __attribute__((destructor)) static void f() { puts(\"end\"); }",
		}, "test last", ""},
		"a destructor that runs at the end": {[]string{
			"test: int main() {}",
			"last: extern \"C\" int puts(const char *); struct Last { ~Last() { puts(\"end\"); } }; static Last last;",
			"empty: struct Empty { ~Empty() {} }; static Empty empty;",
		}, "test last", ""},
		"a list that the linker makes": {[]string{
			"test: " + list + "int main() { return &__stop_list - &__start_list; }",
			"item: __attribute__((used, section(" + section + "))) static int item = 1;",
			"another: __attribute__((used, section(" + section + "))) static int item = 1;",
			"other: static int item = 1; int *other() { return &item; }",
		}, "test item another", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if options != nil && strings.Contains(strings.Join(c.files, ""), "#include") {
				t.Skip("needs headers")
			}
			all := compile(t, options, c.files...)
			p := makePlan(all[0], all, []string{"main", "_main"})
			if got := names(p.need); got != c.need {
				t.Errorf("needs %s, want %s", got, c.need)
			}
			if got := names(p.tests); got != c.tests {
				t.Errorf("other tests: %s, want %s", got, c.tests)
			}
		})
	}
}

func TestGuess(t *testing.T) {
	all := compile(t, nil,
		"test: int area(int); namespace ns { struct Pen { void draw(); }; } int main() { ns::Pen().draw(); return area(2); }",
		"users.lib: int area(int); int use() { return area(1); }",
		"pen.lib: namespace ns { struct Pen { void draw(); }; void Pen::draw() {} }",
		"again.lib: int area(int); int again() { return area(1); }",
		"shapes.lib: int area(int n) { return n * n; }",
		"other.lib: int other;",
	)
	for _, o := range all[2:] {
		o.syms = nil
	}
	// again.cpp mentions area() too: the header decides.
	os.WriteFile(all[0].source, []byte("#include \"lib/shapes.h\"\n"), 0o644)
	x := &test{all: all, object: all[0]}
	all[0].fresh, all[1].fresh = true, true
	p := makePlan(all[0], all, nil)
	prefix := ""
	if runtime.GOOS == "darwin" {
		prefix = "_"
	}
	if got := names(x.guess(p, "undefined reference to `"+prefix+"_Z4areai'\nundefined reference to `"+prefix+"_ZN2ns3Pen4drawEv'")); got != "shapes.lib pen.lib" {
		t.Errorf("tries %s", got)
	}
	if got := names(x.guess(p, "undefined reference to `ns::Pen::draw()'")); got != "pen.lib" {
		t.Errorf("tries %s", got)
	}
	if n := len(p.unsure); n != 4 {
		t.Errorf("%d unsure", n)
	}
}

func TestSave(t *testing.T) {
	dir, to := t.TempDir(), t.TempDir()
	db := `[
 {"directory": "DIR", "file": "all.hpp", "arguments": ["g++", "-x", "c++-header", "all.hpp", "-o", "all.hpp.gch"]},
 {"directory": "DIR", "file": "a.cppm", "arguments": ["g++", "-include", "all.hpp", "-fmodule-mapper=a.map", "-c", "a.cppm", "-o", "a.o"]},
 {"directory": "DIR", "file": "b.cpp", "arguments": ["g++", "-include", "all.hpp", "-c", "b.cpp", "-o", "b.o"]}
]`
	for name, text := range map[string]string{"compile_commands.json": strings.ReplaceAll(db, "DIR", dir), "all.hpp": "", "all.hpp.gch": "", "a.cppm": "", "b.cpp": ""} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	a := &object{path: filepath.Join(dir, "a.o"), source: filepath.Join(dir, "a.cppm")}
	if err := (&test{Options: Options{DB: dir}, object: a}).save(&plan{need: []*object{a}}, to); err != nil {
		t.Fatal(err)
	}
	all, err := compdb.All(to, nil)
	if err != nil || len(all) != 2 || !all[0].Precompiles() || strings.Join(all[1].Args, " ") != "g++ -include all.hpp -fmodule-mapper=a.map -c a.cppm -o a.o" {
		t.Errorf("%+v, %v", all, err)
	}
}
