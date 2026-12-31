package layout

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Several variables or types in a file can have the same name.
func TestSeveral(t *testing.T) {
	const (
		blocks    = "int f(void) { int r = 0; { static int n = 3; r += n; } { static float n = 4; r += (int)n; } return r; }\n"
		overloads = "static int f(int a) { static int n = 3; return n + a; }\nstatic int f(double a) { static float n = 4; return (int)(n + a); }\nint g() { return f(1) + f(1.0); }\n"
		types     = "int f(void) { struct L { int a, b; }; static struct L one; one.a = 1; { struct L { int c, d; }; static struct L two; two.c = 1; return one.a + two.c; } }\n"
		local     = "static int f(int) { struct L { int a, b; }; static L l; return l.a; }\nstatic int f(char) { struct L { int c, d; }; static L l; return l.c; }\nint g() { return f(1) + f('c'); }\n"
		unnamed   = "namespace { typedef struct { int a, b; } P; }\nvoid *p; int f() { P *q = (P *)p; return q->a; }\n"
		cast      = "typedef struct { int a, b; } P;\nvoid *p; int f(void) { return ((P *)p)->a; }\n"
		inline    = "static inline __attribute__((always_inline)) int f(void) { static int n = 3; return ++n; }\nstatic inline __attribute__((always_inline)) int g(void) { static float n = 3; return (int)++n; }\nint h(void) { return f() + g(); }\n"
		modes     = "int f(void) { { enum mode { IDLE, RUN }; static enum mode m; if (m == RUN) return 1; } { enum mode { UP, DOWN }; static enum mode m; if (m == DOWN) return 2; } return 0; }\n"
		members   = "struct A { enum { IDLE, RUN } state; }; struct B { enum { UP, DOWN } state; }; struct A a; struct B b;\n"
		nested    = "int f(void) { int in(int a) { return a; } return in(1); }\nint g(void) { int in(int a) { return a; } return in(1); }\n"
	)
	for _, c := range []struct {
		name, src, was, is string
		want               string // that changed
		cpp, unclear       bool
	}{
		{name: "the first of two blocks", src: blocks, was: "static int n", is: "static float n", want: "variable f::n"},
		{name: "the second of two blocks", src: blocks, was: "static float n", is: "static int n", want: "variable f::n"},
		{name: "both blocks", src: blocks, was: "{ static int n = 3; r += n; } { static float", is: "{ static float n = 3; r += n; } { static int", want: "variable f::n"},
		{name: "a third block", src: blocks, was: "return r", is: "{ static int n; r += n; } return r", want: "variable f::n", unclear: true},
		{name: "another variable", src: blocks, was: "return r", is: "static int m; return r + m"},
		{name: "the first overload", src: overloads, was: "static int n", is: "static float n", want: "variable f::n", cpp: true},
		{name: "the second overload", src: overloads, was: "static float n", is: "static int n", want: "variable f::n", cpp: true},
		{name: "a third overload", src: overloads, was: "int g", is: "int f(char a) { static char n = 3; return n + a; }\nint g", cpp: true},
		{name: "one overload less", src: overloads, was: "static int f(double a) { static float n = 4; return (int)(n + a); }", is: "", cpp: true},
		{name: "another parameter", src: overloads, was: "f(int a) { static int", is: "f(const int &a) { static float", want: "variable f::n", cpp: true},
		{name: "a struct in a block", src: types, was: "int a, b", is: "int b, a", want: "f::L"},
		{name: "a struct in an inner block", src: types, was: "int c, d", is: "int d, c", want: "f::L"},
		{name: "a struct in an overload", src: local, was: "int a, b", is: "int b, a", want: "f::L", cpp: true},
		{name: "a struct in another overload", src: local, was: "int c, d", is: "int d, c", want: "f::L", cpp: true},
		{name: "an unnamed struct in an unnamed namespace", src: unnamed, was: "int a, b", is: "int b, a", want: "::P", cpp: true},
		{name: "an unnamed struct in a cast", src: cast, was: "int a, b", is: "int b, a", want: "an (unnamed struct)|P"},
		{name: "another cast", src: cast, was: "int f", is: "typedef struct { int c; } Q; int g(void) { return ((Q *)p)->c; }\nint f"},
		{name: "an unnamed struct on the stack", src: cast, was: "{ return", is: "{ struct { int x; } s = {1}; if (!p) return s.x; return"},
		{name: "an inlined function", src: inline, was: "static int n", is: "static float n", want: "variable f::n"},
		{name: "another inlined function", src: inline, was: "static float n", is: "static int n", want: "variable g::n"},
		{name: "one more inlined function", src: inline, was: "int h", is: "static inline __attribute__((always_inline)) int e(void) { static char n = 3; return ++n; }\nint i(void) { return e(); }\nint h"},
		{name: "an enum", src: modes, was: "IDLE, RUN", is: "RUN, IDLE", want: "enum f::mode"},
		{name: "another enum", src: modes, was: "UP, DOWN", is: "DOWN, UP", want: "enum f::mode"},
		{name: "an unnamed enum", src: members, was: "IDLE, RUN", is: "RUN, IDLE", want: "enum of state"},
		{name: "another unnamed enum", src: members, was: "UP, DOWN", is: "DOWN, UP", want: "enum of state"},
		{name: "one more unnamed enum", src: members, was: "struct A a", is: "struct C { enum { ON, OFF } state; }; struct C c; struct A a"},
		{name: "a nested function", src: nested, was: "in(int a) { return a; } return in(1); }\nint g", is: "in(char *a) { return *a; } return in(0); }\nint g", want: "function in"},
	} {
		for _, cc := range [][]string{{"gcc", "g++"}, {"clang", "clang++"}, {"clang", "clang++", "-target", "arm64-apple-macos13"}} {
			t.Run(c.name+"/"+strings.Join(cc[1:], " "), func(t *testing.T) {
				if v, _ := exec.Command(cc[0], "--version").Output(); c.src == nested && strings.Contains(string(v), "clang") {
					t.Skip("only gcc has them")
				}
				for i, ext := range []string{".c", ".cpp"} {
					if i == 0 && c.cpp || i == 1 && c.src == nested {
						continue
					}
					if _, err := exec.LookPath(cc[i]); err != nil {
						t.Skip(err)
					}
					read := func(text string) Types {
						t.Helper()
						in := filepath.Join(t.TempDir(), "a"+ext)
						if err := os.WriteFile(in, []byte(text), 0o600); err != nil {
							t.Fatal(err)
						}
						if b, err := exec.Command(cc[i], slices.Concat(cc[2:], []string{"-w", "-g", "-O0", "-fno-inline", "-ffunction-sections", "-fdata-sections", "-c", in, "-o", in + ".o"})...).CombinedOutput(); err != nil {
							t.Fatalf("%v\n%s", err, b)
						}
						types, _, err := Read(in+".o", os.ReadFile)
						if err != nil {
							t.Fatal(err)
						}
						return types
					}
					if !strings.Contains(c.src, c.was) {
						t.Fatalf("no %q", c.was)
					}
					was, is := read(c.src), read(strings.Replace(c.src, c.was, c.is, 1))
					got := Changed(was, is)
					if c.want == "" && len(got) > 0 || c.want != "" && !slices.ContainsFunc(got, func(n string) bool { return slices.Contains(strings.Split(c.want, "|"), n) }) {
						t.Errorf("%s: %q changed, want %q\n%q\n%q", cc[i], got, c.want, was, is)
					} else if c.want != "" && Unclear(c.want, was[c.want], is[c.want]) != c.unclear {
						t.Errorf("%s: unclear is %v", cc[i], !c.unclear)
					}
					after := After(was, is)
					if got := Changed(after, is); c.want == "" && len(got) > 0 {
						t.Errorf("%s: %q changed later", cc[i], got)
					}
					if got := Changed(after, was); c.want == "" && len(got) > 0 {
						t.Errorf("%s: %q changed back", cc[i], got)
					}
				}
			})
		}
	}
}
