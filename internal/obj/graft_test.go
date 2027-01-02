package obj

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/unity"
)

const mark = "#ifdef __cplusplus\nextern \"C\"\n#endif\nvoid " + unity.Mark + "(void) __attribute__((noreturn));\n"

// inOne compiles sources as one file. Those at which only says so lack their bodies.
func inOne(t *testing.T, ext string, sources []string, only int) *File {
	t.Helper()
	text := mark
	for i, s := range sources {
		text += "\n#line 1 \"/p/" + string(rune('a'+i)) + ext + "\"\n"
		if only < 0 || i == only {
			text += s
			continue
		}
		is, ok := unity.Scan(s)
		if !ok {
			t.Fatalf("%s can't be read", s)
		}
		text += is.Without(unity.Body, func(n int) bool { return is.Functions[n].Plain })
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "a"+ext)
	if err := os.WriteFile(src, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	f := openPlain(t, src, filepath.Join(dir, "a.o"))
	f.Places = map[string]Place{}
	for n, s := range f.Defs {
		if s.Atom != nil && s.Atom.Kind == Text {
			f.Places[n] = Place{File: "/p/b" + ext}
		}
	}
	return f
}

// different lists in what two files differ. What a part knows less about, a
// compiler is more careful with: it aligns the stack and expects exceptions.
func different(a, b *File) (out []string) {
	for _, l := range [][2]*File{{a, b}, {b, a}} {
		for n, s := range l[0].Defs {
			if s.Atom == nil || numberedByOrder(n) {
				continue
			}
			if o := l[1].Defs[n]; o == nil || o.Atom == nil || !alike(l[0], s, l[1], o) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type graftCase struct{ name, old, new, why string }

// try puts an edit of b into a file, and compares that with a compile of all.
func (e graftCase) try(t *testing.T, ext, a, b, c string) {
	now := strings.Replace(b, e.old, e.new, 1)
	whole := inOne(t, ext, []string{a, b, c}, -1)
	was, is := inOne(t, ext, []string{a, b, c}, 1), inOne(t, ext, []string{a, now, c}, 1)
	before := maps.Clone(whole.Defs)
	got, names, why := whole.Graft(Part{Was: was, Is: is, Mark: unity.Mark, Source: "/p/b" + ext})
	if e.why == "none" {
		if why != "" || len(names) > 0 {
			t.Fatalf("changed %v, %q", names, why)
		}
		return
	}
	if !strings.HasSuffix(why, e.why) || (why == "") != (e.why == "") {
		t.Fatalf("got %q, wanted %q", why, e.why)
	}
	if why != "" {
		return
	}
	if want := inOne(t, ext, []string{a, now, c}, -1); len(different(got, want)) > 0 {
		t.Errorf("%v differ from a compile of all", different(got, want))
	}
	if !maps.Equal(before, whole.Defs) || len(different(whole, inOne(t, ext, []string{a, b, c}, -1))) > 0 {
		t.Error("the file itself changed")
	}
	if len(names) == 0 {
		t.Error("no function changed")
	}
}

func TestGraft(t *testing.T) {
	const a = `
#include <stdio.h>
static int count = 1;
static int twice(int n) { return 2 * n; }
int first(void) { static int calls; calls++; printf("first %d\n", calls); return twice(count); }
`
	const c = `
#include <stdio.h>
static int unused(void) { return 9; }
int main(void) { printf("%d %d\n", first(), second(1)); return shared(); }
`
	const b = `
static int own = 5;
static const int table[] = {1, 2, 3};
static int shared(void) { return 3; }
static int helper(int n) { return n + own; }
int second(int n) { static int seen; seen += n; printf("second %d\n", seen); return helper(n) + twice(n) + table[n]; }
int third(int n) { printf("third\n"); return n; }
`
	unseen := ""
	if isClang(t) {
		unseen = "none" // who calls Graft has to know that the part lacks it
	}
	for _, e := range []graftCase{
		{"a constant", "return n + own", "return n - own", ""},
		{"a text", `"second %d\n"`, `"now %d\n"`, ""},
		{"a new static", "seen += n;", "static int more = 7; seen += n + more++;", ""},
		{"no static", "static int seen; seen += n; printf(\"second %d\\n\", seen);", "", ""},
		{"a call of a function elsewhere", "return n; }", "return first(); }", ""},
		{"one of a static function elsewhere", "return n; }", "return twice(n); }", ""},
		{"one of nothing", "helper(n) + ", "", ""},
		{"a new call of the system", "return n; }", "return puts(\"x\"); }", ""},
		{"a static function that only another file uses", "return 3; }", "return 4; }", unseen},
		{"no change", "return n; }", "return n; }", "none"},
		{"a new global", "int third", "int fourth(void) { return 1; }\nint third", "fourth is new"},
		{"a global less", "int third(int n) { printf(\"third\\n\"); return n; }", "", "third is gone"},
		{"another size of a static", "static int seen;", "static int seen; static char more[300]; more[n] = 1;", ""},
	} {
		t.Run(e.name, func(t *testing.T) { e.try(t, ".c", a, b, c) })
	}
}

func TestGraftClasses(t *testing.T) {
	const a = `
#include <cstdio>
#include <stdexcept>
#include <string>
#include <vector>
namespace { int seen = 1; int step() { return ++seen; } }
struct Shape { virtual ~Shape(); virtual int area() const; int side = 2; };
template <class T> T larger(T a, T b) { return a < b ? b : a; }
int quiet() { return 1; }
int first() { auto f = [](int n) { return n + seen; }; return f(step()) + larger(1, 2); }
`
	const c = `
static std::vector<int> all(3);
int main() { Shape s; std::string t("x"); try { return s.area() + lazy() + quiet() + ranged(all); } catch (...) { return 1; } }
`
	const b = `
namespace { int mine = 1; }
Shape::~Shape() { printf("gone\n"); }
int Shape::area() const { return side * side; }
static int lazy() { static std::string name("lazy"); return name.size() + mine; }
int ranged(const std::vector<int> &v) { int n = 0; for (int i : v) n += i; std::string s("r"); return n + quiet() + s.size(); }
int folded() { auto g = [](int n) { return n * 2; }; return g(step()); }
int plain() { return step(); }
`
	unseen, lambda := "", ""
	if isClang(t) {
		unseen = "none"
		if f := inOne(t, ".cpp", []string{a, b}, -1); f.Defs["_ZZ6foldedvENK3$_0clEi"] == nil && f.Defs["__ZZ6foldedvENK3$_0clEi"] == nil {
			lambda = "differs in the part" // before version 17, it numbers them through the whole file
		}
	}
	for _, e := range []graftCase{
		{"a method", "side * side", "side * 3", ""},
		{"a destructor", `"gone\n"`, `"away\n"`, ""},
		{"a static object", "name.size() + mine", "name.size() * mine", unseen},
		{"a loop", "n += i;", "n += 2 * i;", ""},
		{"a new template", "return step(); }", "return larger(2.0, 3.0) + step(); }", ""},
		{"a new exception", "return step(); }", "if (step() > 2) throw std::runtime_error(\"x\"); return 1; }", ""},
		{"a new class", "return step(); }", "struct A { int a = 1; int get() { return a; } } a; return a.get() + step(); }", ""},
		{"a new container", "return step(); }", "std::vector<std::string> v; v.push_back(\"x\"); return v.size() + step(); }", ""},
		{"a new lambda", "return step(); }", "auto f = [] { return 3; }; return f() + step(); }", ""},
		{"in a lambda", "n * 2", "n * 3", lambda},
		{"around a lambda", "g(step())", "g(step()) + 1", lambda},
	} {
		if e.name == "a new lambda" && lambda != "" {
			continue // it's right, with another number
		}
		t.Run(e.name, func(t *testing.T) { e.try(t, ".cpp", a, b, c) })
	}
}

func openPlain(t *testing.T, src, out string) *File {
	t.Helper()
	name, def := "CC", "cc"
	if filepath.Ext(src) == ".cpp" {
		name, def = "CXX", "c++"
	}
	cc := os.Getenv(name)
	if cc == "" {
		cc = def
	}
	args := []string{"-g", "-ffunction-sections", "-fdata-sections", "-fno-inline", "-fPIC", "-c", src, "-o", out}
	if !isClang(t) {
		args = append(args, "-fmerge-constants", "-fno-semantic-interposition")
	}
	if b, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	f, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
