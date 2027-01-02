package unity

import (
	"slices"
	"strings"
	"testing"
)

func heads(s *Source) (plain, others []string) {
	for _, f := range s.Functions {
		if f.Plain {
			plain = append(plain, f.Head)
		} else {
			others = append(others, f.Head)
		}
	}
	return plain, others
}

func TestScan(t *testing.T) {
	for _, c := range []struct{ text, plain, others string }{
		{"int f() { return 1; }", "int f ( )", ""},
		{"static int f(int n) { if (n) { return 1; } return 2; }\nint g() { return f(1); }", "static int f ( );int g ( )", ""},
		{"namespace a { namespace { int f() { return 1; } } int g() { return 1; } }\nint h() {}", "int f ( );int g ( );int h ( )", ""},
		{"namespace a::b { int f() {} }", "int f ( )", ""},
		{"inline namespace v1 { int f() {} }", "int f ( )", ""},
		{"extern \"C\" { int f() {} }\nextern \"C\" int g() {}", `int f ( );extern "C" int g ( )`, ""},
		{"struct A { int f() { return 1; } } a;\nint g() {}", "int g ( )", ""},
		{"struct A *f(struct A *a) { return a; }", "struct A * f ( )", ""},
		{"enum E { a, b };\nclass B : public C<(1 > 0)> { void f() {} };\nint g() {}", "int g ( )", ""},
		{"struct alignas(8) A { int f() {} };", "", ""},
		{"enum E : decltype(1) { a };", "", ""},
		{"int A::f() const { return 1; }\nA::~A() {}\nvoid A::g() && noexcept(true) {}", "int A :: f ( ) const;A :: ~ A ( );void A :: g ( ) & & noexcept ( )", ""},
		{"A::A(int n) : B(n), x{1}, y(2) { z = 1; }\nA::A() : x{1} {}", "A :: A ( ) : B ( ) , x { } , y ( );A :: A ( ) : x { }", ""},
		{"bool operator==(A a, A b) { return true; }\nint A::operator()(int n) { return n; }\nA::operator bool() const { return true; }\nA &A::operator=(const A &) { return *this; }",
			"bool operator = = ( );int A :: operator ( ) ( );A :: operator bool ( ) const;A & A :: operator = ( )", ""},
		{"std::map<int, std::vector<int>> f() {}\nstd::function<int(int)> g() {}", "std :: map < int , std :: vector < int > > f ( );std :: function < int ( ) > g ( )", ""},
		{"template <class T> T f(T t) { return t; }\ninline int g() {}\nconstexpr int h() { return 1; }\nauto i() { return 1; }\nauto j() -> int { return 1; }", "auto j ( ) -> int",
			"template < class T > T f ( );inline int g ( );constexpr int h ( );auto i ( )"},
		{"template <> int f<int>(int t) { return t; }\nint g() {}", "int g ( )", "template < > int f < int > ( )"},
		{"int a[] = {1, 2};\nauto f = [](int n) { return n; };\nint b{f(1)};\nstd::vector<int> v(3);\nint g() {}", "int g ( )", ""},
		{"int f() try { return 1; } catch (...) { return 2; }\nint g() {}", "int g ( )", "int f ( ) try"},
		{"int f(a) int a; { return a; }\nint g() {}", "int g ( )", ""},
		{"int f() {\n#ifdef A\n  if (a) {\n#else\n  if (b) {\n#endif\n  }\n}", "!", ""},
		{"int f() {\n#ifdef A\n  a();\n#else\n  b();\n#endif\n}\nint g() {\n#define X 1\n}\nint h() {\n#pragma pack(1)\n}\nint i() {\n#include \"x\"\n}", "int f ( )", "int g ( );int h ( );int i ( )"},
		{"#ifdef __cplusplus\nextern \"C\" {\n#endif\nint f() {}\n#ifdef __cplusplus\n}\n#endif\nint g() {}", "int f ( );int g ( )", ""},
		{"int f(int a,\n#ifdef B\n int b,\n#endif\n int c) {}\nint\n#ifdef B\ng(int n)\n#else\ng()\n#endif\n{}", "int f ( )", ""},
		{"const char *f() { return \"}\\\"\" \"{\"; /* } */ // }\n}\nchar g() { return '}'; }\nauto s = R\"x(} )\" )x\"; int h() { return 1'000; }", "const char * f ( );char g ( );int h ( )", ""},
		{"int f() __attribute__((noinline)) {}\n__attribute__((always_inline)) int g() {}\n[[nodiscard]] int h() {}\n[[gnu::constructor]] void i() {}\n__attribute__((format(printf, 1, 2))) void j(const char *, ...) {}",
			"int f ( ) __attribute__ ( );[ ] int h ( );__attribute__ ( ) void j ( )", "__attribute__ ( ) int g ( );[ ] void i ( )"},
		{"template <class T> concept C = requires(T t) { t.x; };\nint f() {}", "int f ( )", ""},
		{"TEST(a, b) { int x; }\nint f() {}", "TEST ( );int f ( )", ""},
		{"int f() { } }", "!", ""},
		{"int f() {", "!", ""},
		{"int f() { // a \\\n } \n}", "!", ""},
		{"int f() { char c = 'a; }\n'; }", "!", ""},
	} {
		s, ok := Scan(c.text)
		if !ok || c.plain == "!" {
			if ok || c.plain != "!" {
				t.Errorf("%s: read is %v", c.text, ok)
			}
			continue
		}
		plain, others := heads(s)
		if got := strings.Join(plain, ";"); got != c.plain {
			t.Errorf("%s:\n plain:  %s\n wanted: %s", c.text, got, c.plain)
		}
		if got := strings.Join(others, ";"); got != c.others {
			t.Errorf("%s:\n others: %s\n wanted: %s", c.text, got, c.others)
		}
	}
}

func TestWithout(t *testing.T) {
	text := "#include \"a.h\"\n#include <b.h>\n#include \"gone.h\"\nint x = 1;\nint f() {\n  return x;\n}\ninline int g() {\n  return 1;\n}\nint h() { return 2; }\n"
	s, ok := Scan(text)
	if !ok {
		t.Fatal("it can't be read")
	}
	s, ok = Absolute(s, "/p/", func(path string) bool { return path == "/p/a.h" })
	if !ok {
		t.Fatal("its includes are unclear")
	}
	got := Outline(s, "/p/x.cpp", func(i int) bool { return s.Functions[i].Plain })
	want := "#pragma GCC system_header\n#line 1 \"/p/x.cpp\"\n#include \"/p/a.h\"\n#include <b.h>\n#include \"gone.h\"\nint x = 1;\nint f() { hotcraft_left_out(); \n\n}\ninline int g() {\n  return 1;\n}\nint h() { hotcraft_left_out(); }\n"
	if got != want {
		t.Errorf("got %q\nwanted %q", got, want)
	}
	for _, l := range []string{"#include HEADER", "#include_next <a.h>", "#if __has_include(\"a.h\")\n#endif", "#embed \"a\""} {
		if s, ok := Scan(l + "\n"); !ok {
			t.Errorf("%s can't be read", l)
		} else if _, ok := Absolute(s, "/p/", func(string) bool { return true }); ok {
			t.Errorf("%s was clear", l)
		}
	}
}

func TestRead(t *testing.T) {
	f, ok := Read("/* generated by CMake */\n\n#define ID a\n#include \"/p/a.cpp\"\n#undef ID\n\n#include \"/p/b.cpp\"\n#undef ID\n")
	if !ok || len(f.Includes) != 2 || f.Includes[0].Path != "/p/a.cpp" || f.Includes[1].Path != "/p/b.cpp" {
		t.Fatalf("got %+v, %v", f, ok)
	}
	others := []string{"/t/a", "/t/b"}
	start, end := f.Start("/p/u.cpp", 0, others), f.End("/p/u.cpp", 0, others)
	if want := "#ifdef __cplusplus\nextern \"C\"\n#endif\nvoid hotcraft_left_out(void) __attribute__((noreturn));\n#line 1 \"/p/u.cpp\"\n/* generated by CMake */\n\n#define ID a\n\n"; start != want {
		t.Errorf("starts with %q, wanted %q", start, want)
	}
	if want := "\n#line 4 \"/p/u.cpp\"\n\n#undef ID\n\n\n#include \"/t/b\"\n#line 7 \"/p/u.cpp\"\n\n#undef ID\n\n"; end != want {
		t.Errorf("ends with %q, wanted %q", end, want)
	}
	if start := f.Start("/p/u.cpp", 1, others); !strings.Contains(start, "#include \"/t/a\"\n") || strings.Contains(start, "/t/b") {
		t.Errorf("the second one starts with %q", start)
	}
	for _, text := range []string{"#include \"a.cpp\"\n", "#include \"a.cpp\"\n#include \"b.cpp\"\nint x;\n", "#ifdef A\n#include \"a.cpp\"\n#endif\n#include \"b.cpp\"\n", "#include \"a.h\"\n#include \"b.h\"\n", "#pragma pack(1)\n#include \"a.cpp\"\n#include \"b.cpp\"\n"} {
		if _, ok := Read(text); ok {
			t.Errorf("%q is a unity file", text)
		}
	}
}

// text is as gcc writes it with -E -dD.
const preprocessed = `# 0 "u.cpp"
# 1 "/p/a.cpp" 1
#define AUTO auto
#define OPEN if (1) {
#define NEXT __COUNTER__
#define UNIQUE(x) x ## NEXT
auto f() {
  return 1;
}
int g() { return 2; }
int h() { if (1) { } }
# 20 "/p/a.cpp"
int i() {
# 1 "/p/list.inc" 1
 } } }
# 22 "/p/a.cpp" 2
}
`

func TestPlain(t *testing.T) {
	v := Look(preprocessed, "/p", []string{"/p/a.cpp"})
	for _, c := range []struct {
		text string
		want []bool
	}{
		{"\n\n\n\nAUTO f() {\n  return 1;\n}\nint g() { return 2; }\n", []bool{false, true}},
		{"\n\n\n\nauto f() -> int {\n  return 1;\n}\nint g() { return 2; }\n", []bool{false, true}},
		{"\n\n\n\n\n\n\nint g() { return 2; } int g2() { return 2; }\n", []bool{false, false}},
		{"\n\n\n\n\n\n\n\nint h() { OPEN CLOSE }\n", []bool{false}},
		{"\n\n\n\n\n\n\nint g() {\n return 2; }\n", []bool{false}},
	} {
		s, ok := Scan(c.text)
		if !ok {
			t.Fatalf("%q can't be read", c.text)
		}
		if got := v.Plain(s, "/p/a.cpp"); !slices.Equal(got, c.want) {
			t.Errorf("%q: got %v, wanted %v", c.text, got, c.want)
		}
	}
	for text, want := range map[string]string{"int a = NEXT;": "NEXT", "int UNIQUE(a);": "UNIQUE", "int a = __COUNTER__;": "__COUNTER__", "#define X __COUNTER__\n": "__COUNTER__", "int a;": ""} {
		s, _ := Scan(text)
		if got := v.Counts(s); got != want {
			t.Errorf("%q counts with %q, wanted %q", text, got, want)
		}
	}
}

func TestOnly(t *testing.T) {
	v := Look("#define OPEN if (1) {\n#define NEXT __COUNTER__\n#define OPENS OPEN\n#define PACK _Pragma(\"pack(1)\")\n#define TEXT(x) _Pragma(#x)\n#define QUIET _Pragma(\"GCC diagnostic push\")\n", "/p", nil)
	const text = "#include <a>\nint x;\nint f() {\n  return 1;\n}\ninline int g() { return 2; }\nint h() { return 3; }\nvoid k() {}\n"
	was, _ := Scan(text)
	plain := []bool{true, false, true, true}
	for _, c := range []struct {
		old, new string
		only     bool
	}{
		{"return 1;", "// more\n  int y = 2;\n  return y;", true},
		{"return 3;", "return 4;", true},
		{"return 3;", "return [] { return 4; }();", true},
		{"k() {}", "k() { x++; }", true},
		{" return 3; }", "}", true},
		{"k() {}", "k() {} int l;", false},
		{"return 2;", "return 4;", false},
		{"int x;", "int x = 1;", false},
		{"int x;", "int x; // why", true},
		{"int h()", "int h(int n)", false},
		{"int h()", "static int h()", false},
		{"int h() {", "int k() { return 1; }\nint h() {", false},
		{"<a>", "<b>", false},
		{"return 3;", "return NEXT;", false},
		{"return 3;", "OPEN return 3; }", false},
		{"return 3;", "OPENS return 3; }", false},
		{"return 3;", "\n#define A 1\nreturn A;", false},
		{"return 3;", "\n#ifdef A\nreturn 4;\n#endif\nreturn 3;", true},
		{"return 3;", "PACK return 4;", false},
		{"return 3;", "TEXT(pack(1)) return 4;", false},
		{"return 3;", "_Pragma(\"pack(1)\") return 4;", false},
		{"return 3;", "_Pragma(\"GCC diagnostic push\") QUIET return 4;", true},
		{"return 3;", "}", false},
		{"return 3;", "{", false},
	} {
		is, ok := Scan(strings.Replace(text, c.old, c.new, 1))
		if only := ok && v.Only(was, is, plain) == ""; only != c.only {
			t.Errorf("%q to %q: got %v", c.old, c.new, only)
		}
	}
}
