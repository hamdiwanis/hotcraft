package decl

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestMadeFrom(t *testing.T) {
	const others = "\nint other() { return OTHER; }\n#define OTHER 1\n"
	for _, c := range []struct{ old, new, want string }{
		{"#define K 10\nint f() { return K; }", "#define K 20", "K"},
		{"#define K 10\nint f() { return K; }", "#define K  10 // ten", ""},
		{"#define K 10\nint f() { return K; }", "", ""},
		{"#define K 10\nint f() { return 1; }", "#define K 20", ""},
		{"#define K 10\n#define L (K * 2)\nint f() { return L; }", "#define K 20\n#define L (K * 2)", "K"},
		{"#define L(x) \\\n (x * 2)\nint f() { return L(1); }", "#define L(x) \\\n (x * 3)", "L"},
		{"#define S \"one\"\nconst char *f() { return S; }", "#define S \"two\"", "S"},
		{"#define C 'a'\nchar f() { return C; }", "#define C 'b'", "C"},
		{"const int K = 10;\nint f() { return K; }", "const int K = 20;", "K"},
		{"static const float K[] = {1, 2};\nfloat f() { return K[0]; }", "static const float K[] = {1, 3};", "K"},
		{"constexpr int K{10}, L = 2;\nint f() { return K; }", "constexpr int K{20}, L = 2;", "K L"},
		{"extern const int K;\nconst int K = 1;\nint f() { return K; }", "const int K = 1;", ""},
		{"const char *s = \"one\";\nconst char *f() { return s; }", "const char *s = \"two\";", ""},
		{"int k = 10;\nint f() { return k; }", "int k = 20;", ""},
		{"enum { A, B = 3, C };\nint f() { return C; }", "enum { A, B = 4, C };", "C"},
		{"enum class E : int { A, B };\nE f() { return E::B; }", "enum class E : int { A, N, B };", "B"},
		{"enum class E : int { A, B };\nE f() { return E::A; }", "enum class E : int { A, N, B };", ""},
		{"enum E { A, B };\nenum E f(void) { return B; }", "enum E { N, A, B };", "B"},
		{"struct T { static constexpr int K = 1; int f() const { return K; } };", "struct T { static constexpr int K = 2; };", "K"},
		{"#define K 1\nstruct T { T(); int a; };\nT::f() : a(K) {}", "#define K 2", "K"},
		{"#define K 1\nstatic int f(int x)\n{\n#if K > 1\n\treturn x;\n#endif\n\treturn 0;\n}", "#define K 2", "K"},
		{"int f() {\n#ifdef FAST\n\treturn 2;\n#endif\n\treturn 1;\n}", "#define FAST", "FAST"},
		{"#define FAST\nint f() {\n#ifdef FAST\n\treturn 2;\n#endif\n\treturn 1;\n}", "", "FAST"},
		{"#define M 1\n#if M == 1\n#define K 1\n#else\n#define K 2\n#endif\nint f() { return K; }", "#define M 2\n#if M == 1\n#define K 1\n#else\n#define K 2\n#endif", "M"},
		{"#define K 1\nconstexpr int g() { return K; }\nint f() { return g(); }", "#define K 2\nconstexpr int g() { return K; }", "K"},
		{"constexpr int g() { return 1; }\nint f() { return g(); }", "constexpr int g() { return 2; }", "g"},
		{"#define K 1\nauto f = [] { return K; };", "#define K 2", "K"},
		{"#define K 1\nint (*const f[])() = {[] { return K; }};", "#define K 2", "K"},
		{"#define K 1\nMACRO(f)", "#define K 2\nMACRO(f)", "K"},
	} {
		was, is := view(c.old+others), view(c.new+others)
		if got := strings.Join(slices.Sorted(maps.Keys(is.Differ(was.From("f", false)))), " "); got != c.want {
			t.Errorf("%q to %q: %q, want %q", c.old, c.new, got, c.want)
		}
	}
	was, is := view("#define K 1\nstatic int g() { return K; }\nint f() { return g(); }"), view("#define K 2")
	for _, inlined := range []bool{false, true} {
		if got := len(is.Differ(was.From("f", inlined))); (got == 1) != inlined {
			t.Errorf("inlined %v: %d", inlined, got)
		}
	}
	was, is = view("#define K 1\n", "int f() { return K; }"), view("#define K 2\n", "int f() { return K; }")
	if got := is.Differ(was.From("f", false)); got["K"] == "" {
		t.Error("K is in another file")
	}
}
