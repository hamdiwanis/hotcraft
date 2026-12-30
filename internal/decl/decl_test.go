package decl

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func view(texts ...string) *View {
	var files []*File
	for _, t := range texts {
		files = append(files, Read([]byte(t)))
	}
	return NewView(files)
}

func list(names map[string]bool) string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(names)) {
		if names[n] {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

func TestChanged(t *testing.T) {
	const other = "\nint other(int x);\n"
	for _, c := range []struct{ old, new, want string }{
		{"__attribute__((noreturn)) void fail(int);", "void fail(int);", "fail"},
		{"[[noreturn]] void fail(int);", "void fail(int);", "fail"},
		{"_Noreturn void fail(int);", "void fail(int);", "fail"},
		{"void fail(int) __attribute__((noreturn));", "void fail(int);", "fail"},
		{"void f() noexcept;", "void f();", "f"},
		{"void f() noexcept(true);", "void f() noexcept(false);", "f"},
		{"void f(int  a); // one", "void f(int a); /* two */", ""},
		{"void f(int a);\nvoid g();", "void g();\nvoid f(int a);", ""},
		{"inline int in(int x) { return f(x); }", "inline int in(int x) { return f(x) + 1; }", ""},
		{"class A : B<int> {\npublic:\n\tA(int) noexcept : a{1}, b(2) {}\n\tvirtual void go() const;\n\tint a, b;\n};", "class A : B<int> {\npublic:\n\tA(int) noexcept : a{1}, b(3) {}\n\tvirtual void go() const noexcept;\n\tint a, b;\n};", "b go"},
		{"namespace n { extern \"C\" { int f(int); } }", "namespace n { extern \"C\" { int f(long); } }", "f"},
		{"struct A { A &operator+(int) noexcept; bool operator()(int); };", "struct A { A &operator+(int); bool operator()(int); };", "operator"},
		{"#define DIES __attribute__((noreturn))\nDIES void fail(int);\nvoid g();", "#define DIES\nDIES void fail(int);\nvoid g();", "fail"},
		{"#define A \\\n __attribute__((noreturn))\n#define B A\nB void fail(int);\nvoid g();", "#define A\n#define B A\nB void fail(int);\nvoid g();", "fail"},
		{"#define MAX 10\nvoid g();", "#define MAX 11\nvoid g();", ""},
		{"#define SAFE 1\n#if SAFE\nvoid g() noexcept;\n#else\nvoid g();\n#endif", "#define SAFE 0\n#if SAFE\nvoid g() noexcept;\n#else\nvoid g();\n#endif", "g other"},
		{"#if 1\nvoid g() noexcept;\n#else\nvoid g();\n#endif", "#if 0\nvoid g() noexcept;\n#else\nvoid g();\n#endif", "g other"},
		{"typedef int num;\nint f(num);\nint g(int);", "typedef long num;\nint f(num);\nint g(int);", "f"},
		{"typedef void (*call)(int);\nvoid f(call);", "typedef void (*call)(int) __attribute__((noreturn));\nvoid f(call);", "f"},
		{"using num = int;\nint f(num);\nint g(int);", "using num = long;\nint f(num);\nint g(int);", "f"},
		{"struct P { int a; };\nstruct P *make(void) { return 0; }\nint after(void);", "struct P { int a; };\nstruct P *make(void) { return 0; }\nint after(long);", "after"},
		{"const char *s = \"void f(\";\nconst char *r = R\"(})\";\nint x[a[1]];\nvoid f();", "const char *s = \"void f(\";\nconst char *r = R\"(})\";\nint x[a[1]];\nvoid f() noexcept;", "f"},
		{"#ifdef A\nint f(int a) {\n#else\nint f() {\n#endif\n\treturn 1;\n}\nvoid g() noexcept;", "#ifdef A\nint f(int a) {\n#else\nint f() {\n#endif\n\treturn 1;\n}\nvoid g();", "f g other"},
	} {
		if got := list(Changed(view(c.old+other), view(c.new+other))); got != c.want {
			t.Errorf("%q to %q: %q, want %q", c.old, c.new, got, c.want)
		}
	}
	same, macro := Read([]byte("DIES void fail(int);\nvoid g();")), Read([]byte("#define DIES [[noreturn]]"))
	if got := list(Changed(NewView([]*File{same, macro}), NewView([]*File{same, Read([]byte("#define DIES"))}))); got != "fail" {
		t.Errorf("a macro from another header: %q", got)
	}
	if got := list(Changed(NewView([]*File{same, macro}), NewView([]*File{macro, same}))); got != "" {
		t.Errorf("nothing changed: %q", got)
	}
}

func TestBroken(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		{"__attribute__((noreturn)) void fail(int);", "void fail(int);", "fail"},
		{"__attribute__((__noreturn__, cold)) void fail(int);", "__attribute__((cold)) void fail(int);", "fail"},
		{"void f(int a) noexcept;", "void f(int count) noexcept;", ""},
		{"void f(int a);", "void f(int a, int b = 3);", ""},
		{"void f() noexcept(sizeof(int) == 4);", "void f() noexcept(sizeof(int) == 8);", "f"},
		{"void f() throw();", "void f();", "f"},
		{"struct A { void go() const noexcept; };", "struct A { void go() const; };", "go"},
		{"#define DIES [[noreturn]]\n#define MAX 3\nDIES void f(int a);\nvoid g(int a = MAX);", "#define DIES\n#define MAX 4\nDIES void f(int a);\nvoid g(int a = MAX);", "f"},
		{"#if 1\nvoid f() noexcept;\n#else\nvoid f();\n#endif\nvoid g();", "#if 0\nvoid f() noexcept;\n#else\nvoid f();\n#endif\nvoid g();", "f"},
		{"void f(); void fail(int);", "void f() noexcept; [[noreturn]] void fail(int);", ""},
		{"void f() { throw 1; }", "void f() { throw 2; }", ""},
		{"void f(int);", "__attribute__((ms_abi)) void f(int);", "f"},
		{"void f(int) __attribute__((sysv_abi));", "void f(int) __attribute__((__ms_abi__));", "f"},
		{"void f(int); void g();", "void __regcall f(int); void g();", "f"},
		{"#define A\nA void f(int);\nvoid g();", "#define A __attribute__((vectorcall))\nA void f(int);\nvoid g();", "f"},
		{"__attribute__((ms_abi)) void f(int a);", "__attribute__((ms_abi)) void f(int b);", ""},
	} {
		if got := list(Broken(view(c.old), view(c.new))); got != c.want {
			t.Errorf("%q to %q: %q, want %q", c.old, c.new, got, c.want)
		}
	}
}

func TestFixed(t *testing.T) {
	v := view(`
__attribute__((const)) int one(int x);
int two(int x) __attribute__((__pure__, nothrow));
[[gnu::const]] int three(int x);
#define COMPUTES __attribute__((pure))
COMPUTES int four(int x);
int five(int x) G_GNUC_CONST;
__attribute_const__ int six(int x);
const char *no(const char *x) const;
std::vector<int>::const_iterator neither(int x);
__attribute__((noinline)) const int nor(int x);
`, "COMPUTES int seven(int x);")
	if got := list(v.Fixed()); got != "five four one seven six three two" {
		t.Error(got)
	}
	if len((*View)(nil).Fixed()) > 0 || len(Changed(nil, v)) > 0 {
		t.Error("a view that isn't there")
	}
}

func TestHas(t *testing.T) {
	for _, c := range []struct {
		names, symbol string
		want          bool
	}{
		{"fail", "fail", true},
		{"fail", "_fail", true},
		{"fail", "failed", false},
		{"fail", "_Z4faili", true},
		{"fail", "_ZN2my4failEi", true},
		{"fail", "_ZNK2my4failEi", true},
		{"fail", "_ZL4faili", true},
		{"fail", "_Z6failedi", false},
		{"A", "_ZN1AC1Ei", true},
		{"operator", "_ZplRK1AS1_", true},
		{"operator", "_ZN1AplERKS_", true},
		{"operator", "_ZN1AIiEplERKS_", true},
		{"operator", "_ZN1A3fooEi", false},
		{"operator", "_Z3fooi", false},
	} {
		if got := Has(map[string]bool{c.names: true}, c.symbol); got != c.want {
			t.Errorf("%s in %s: %v", c.names, c.symbol, got)
		}
	}
}

// #if and #else with braces of their own give every name the whole file.
func TestLongOpenFile(t *testing.T) {
	var b strings.Builder
	b.WriteString("#if A\nvoid f() {\n#else\nvoid g() {\n#endif\n}\n")
	for i := range 4000 {
		fmt.Fprintf(&b, "void f%d(int a, int b) { call%d(a, b, \"text\"); }\n", i, i)
	}
	text := b.String()
	old, now := view(text), view(strings.Replace(text, "call7(a", "call7(b", 1))
	began := time.Now()
	if got := Broken(old, now); len(got) > 0 {
		t.Errorf("%d are broken", len(got))
	}
	Changed(old, now)
	now.Fixed()
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("it took %v", took)
	}
	if got := Broken(view(strings.Replace(text, "void f8(", "[[noreturn]] void f8(", 1)), old); !got["f8"] {
		t.Error("f8 isn't broken")
	}
}
