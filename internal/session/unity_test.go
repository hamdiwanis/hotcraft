package session

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// notTheSame lists in what the result for a part differs from a compile of all. A
// compiler is more careful with what it only knows the head of, so a function can
// align the stack or expect exceptions without need.
func notTheSame(part, all compiled) (out []string) {
	for _, l := range [][2]*obj.File{{part.file, all.file}, {all.file, part.file}} {
		for n, s := range l[0].Defs {
			if s.Atom != nil && !obj.IsStartup(n) && !strings.Contains(n, "GCC_except_table") && !l[0].Alike(n, l[1]) {
				out = append(out, n)
			}
		}
	}
	for n, l := range all.types {
		if part.types[n] != l {
			out = append(out, "type "+n)
		}
	}
	for n, p := range all.file.Places {
		if part.file.Places[n] != p {
			out = append(out, "place of "+n)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type unitySession struct {
	*Session
	t    *testing.T
	u    *unit
	dir  string
	text map[string]string
}

func startUnity(t *testing.T, ext string, files map[string]string, options ...string) *unitySession {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cc := cmp.Or(os.Getenv("CC"), "cc")
	if ext != ".c" {
		cc = cmp.Or(os.Getenv("CXX"), "c++")
	}
	source := filepath.Join(dir, "unity"+ext)
	u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: append([]string{cc, "-g", "-c", source, "-o", "a.o"}, options...)}}
	u.key = u.Entry.Key()
	s := &unitySession{&Session{tmp: t.TempDir(), units: []*unit{u}}, t, u, dir, files}
	old := time.Now().Add(-time.Hour)
	for name, text := range files {
		s.write(name, text)
		os.Chtimes(filepath.Join(dir, name), old, old)
	}
	s.startFaster(false)
	t.Cleanup(func() {
		s.faster.stop()
		s.faster.wg.Wait()
	})
	return s
}

func (s *unitySession) write(name, text string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.dir, name), []byte(text), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

// ready prepares the part of a source.
func (s *unitySession) ready(name string) error {
	s.t.Helper()
	s.write(name, s.text[name])
	file, names := s.u.parts()
	if file == nil {
		s.t.Fatal("it isn't a unity file")
	}
	for range 20 {
		done, why, err := s.unite(s.u, file, names)
		if done || err != nil {
			return err
		} else if why != changedMeanwhile {
			s.t.Fatalf("not prepared: %q", why)
		}
	}
	s.t.Fatal("its files keep changing")
	return nil
}

func TestUnityDecision(t *testing.T) {
	const a = `#include "shared.h"
#define STEP 1
static int count = 1;
static int lent(int n) { return n + STEP; }
int first() { static int calls; return lent(calls++) + count; }
int leaf() { return 1; }
Iter<int> iter{&count};
int read() { return (*iter).value; } // the part doesn't know the layout of Box<int>
`
	const b = `#include "shared.h"
#define TWICE(x) ((x) * 2)
#define BEGIN {
#define END }
namespace { int seen; int see() { return ++seen; } }
int Shape::area() const { return side * side; }
Shape::~Shape() { see(); }
int second(int n) {
  std::string s("second");
  return lent(n) + see() + s.size() + larger(n, 2);
}
static inline int quick() { return 7; }
auto guess() { return 8; }
template <class T> T third(T n) { return n * 3; }
int values = 4;
int uses() { return quick() + guess() + third(5) + values; }
int line() { return __LINE__; }
int folded() { auto f = [](int n) { return n + 1; }; return f(1); }
#if STEP == 2
int other() { return 1; }
#endif
int last() { return 9; }
void nothing() {}
`
	const c = `int main() { Shape s; try { return s.area() + first() + second(1) + uses() + leaf(); } catch (...) { return 1; } }
`
	s := startUnity(t, ".cpp", map[string]string{
		"unity.cpp": "#include \"a.cpp\"\n#include \"b.cpp\"\n#include \"c.cpp\"\n", "a.cpp": a, "b.cpp": b, "c.cpp": c,
		"shared.h": "#pragma once\n#include <string>\nstruct Shape { int side = 2; virtual int area() const; virtual ~Shape(); };\ntemplate <class T> T larger(T a, T b) { return a < b ? b : a; }\ntemplate <class T> struct Box { T value; };\ntemplate <class T> struct Iter { using value_type = Box<T>; T *at; value_type operator*() const { return {*at}; } };\n",
	}, "-std=c++17")
	if err := s.ready("b.cpp"); err != nil {
		t.Fatal(err)
	}
	const depends = "other files may depend on what changed"
	for _, e := range []struct{ name, file, old, new, why string }{
		{"a body", "b.cpp", "s.size()", "2 * s.size()", ""},
		{"more lines", "b.cpp", "  std::string s", "\n\n  // why\n  std::string s", ""},
		{"a new static", "b.cpp", "return 9;", "static int n = 5; return ++n;", ""},
		{"a new class", "b.cpp", "return 9;", "struct Inner { int a = 3; int get() { return a; } } i; return i.get();", ""},
		{"a new instance", "b.cpp", "return 9;", "return larger(2.5, 1.0);", ""},
		{"a new lambda", "b.cpp", "return 9;", "auto f = [] { return 4; }; return f();", ""},
		{"in a lambda", "b.cpp", "return n + 1; }", "return n + 2; }", ""},
		{"an empty body", "b.cpp", "nothing() {}", "nothing() { static int n = 3; ++n; }", ""},
		{"a method", "b.cpp", "side * side", "side + side", ""},
		{"a destructor", "b.cpp", "{ see(); }", "{ see(); see(); }", ""},
		{"a name of an earlier file", "b.cpp", "return 9;", "return lent(count) + STEP;", ""},
		{"its own macro", "b.cpp", "return 9;", "return TWICE(4);", ""},
		{"an anonymous namespace", "b.cpp", "return ++seen;", "return seen += 2;", ""},
		{"a macro that leaves a bracket open", "b.cpp", "return 9;", "if (values) BEGIN return 3; END return 9;", "int last ( ) has macros or directives that others may depend on"},
		{"a new macro", "b.cpp", "return 9;", "\n#define MORE 3\n  return MORE;", "int last ( ) has macros or directives that others may depend on"},
		{"what only another file had", "b.cpp", "return 9;", "return (*iter).value;", ""},
		{"a counter", "b.cpp", "return 9;", "return __COUNTER__;", "it uses __COUNTER__"},
		{"an inline function", "b.cpp", "return 7;", "return 6;", depends},
		{"an unknown result", "b.cpp", "return 8;", "return 8.5;", depends},
		{"a template", "b.cpp", "return n * 3;", "return n * 4;", depends},
		{"an initial value", "b.cpp", "values = 4", "values = 5", depends},
		{"a parameter", "b.cpp", "int last()", "int last(int = 0)", depends},
		{"a new function", "b.cpp", "int last()", "int more() { return 1; }\nint last()", depends},
		{"a function less", "b.cpp", "int last() { return 9; }\n", "", depends},
		{"code that isn't compiled", "b.cpp", "int other() { return 1; }", "int other() { return 2; }", depends},
		{"a mistake", "b.cpp", "return 9;", "return nine;", "it doesn't compile"},
		{"an open comment", "b.cpp", "return 9;", "return 9; /*", "b.cpp can't be read"},
		{"another source", "a.cpp", "return n + STEP;", "return n - STEP;", "nothing was prepared for a.cpp"},
		{"a header", "shared.h", "side = 2", "side = 3", "shared.h changed"},
		{"the unity file", "unity.cpp", "#include \"c.cpp\"\n", "#include \"c.cpp\"\n#define MORE\n", "unity.cpp changed"},
	} {
		if strings.Count(s.text[e.file], e.old) != 1 {
			t.Fatalf("%s: %q isn't there once", e.name, e.old)
		}
		s.write(e.file, strings.Replace(s.text[e.file], e.old, e.new, 1))
		part, ok, err := s.compilePart(t.Context(), s.u, "")
		if err != nil {
			t.Fatalf("%s: %v", e.name, err)
		}
		if part.whole != e.why || ok != (e.why == "") {
			t.Errorf("%s: a part is %v, %q, wanted %q", e.name, ok, part.whole, e.why)
		}
		if ok {
			all, err := s.compileWith(t.Context(), s.u, nil, "", "")
			if err != nil {
				t.Fatalf("%s: %v", e.name, err)
			}
			if d := notTheSame(part, all); len(d) > 0 {
				t.Errorf("%s: %q differ from a compile of all", e.name, d)
			}
		}
		s.write(e.file, s.text[e.file])
	}
}

func TestUnityRefusal(t *testing.T) {
	for _, c := range []struct {
		name, text, why string
		options         []string
	}{
		{"a counter", "int n = __COUNTER__;\nint f() { return 1; }\n", "b.cpp uses __COUNTER__", nil},
		{"a counter in a macro", "#define NEXT __COUNTER__\nint f() { return NEXT; }\n", "b.cpp uses __COUNTER__", nil},
		{"how deep it's included", "int f() { return __INCLUDE_LEVEL__; }\n", "b.cpp has __INCLUDE_LEVEL__", nil},
		{"a macro names a header", "#define H <stddef.h>\n#include H\nint f() { return 1; }\n", "a macro names a header in b.cpp", nil},
		{"only templates", "template <class T> T f(T n) { return n; }\n", "no function of b.cpp", nil},
		{"optimised", "int f() { return 1; }\n", "the compiler optimises it as a whole", []string{"-O2"}},
		{"a sanitizer", "int f() { return 1; }\n", "its command has -fsanitize=undefined", []string{"-fsanitize=undefined"}},
	} {
		s := startUnity(t, ".cpp", map[string]string{"unity.cpp": "#include \"a.cpp\"\n#include \"b.cpp\"\n", "a.cpp": "int a() { return 1; }\n", "b.cpp": c.text}, c.options...)
		if err := s.ready("b.cpp"); err == nil || !strings.HasPrefix(err.Error(), c.why) {
			t.Errorf("%s: got %v, wanted %q", c.name, err, c.why)
		}
	}
}
