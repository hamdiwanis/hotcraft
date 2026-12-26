package layout

import (
	"slices"
	"testing"
)

func TestBlocksThatChange(t *testing.T) {
	const ones, tens = "static int n; if (!n) n = 10; r = n;", "static int n; if (!n) n = 20; r = n * 100;"
	two := func(first, one, second, other, end string) string {
		return "int g(int);\n#define ONCE(x) do { static int n; if (!n++) g(x); } while (0)\nint f(int k) {\n\tint r = 0;\n\t" + first + " {\n\t\t" + one + "\n\t}\n\t" + second + " {\n\t\t" + other + "\n\t}\n\t" + end + "\n\treturn r;\n}\n"
	}
	was := two("if (k)", ones, "else", tens, "")
	cases := two("if (k == 1)", ones, "if (k == 2)", ones, "")
	const macros = "int g(int);\n#define ONCE(x) do { static int n; if (!n++) g(x); } while (0)\nint f(int k) {\n\tONCE(1);\n\tk++;\n\tONCE(2);\n\treturn k;\n}\n"
	macro := func(one, between, two string) string {
		return "int g(int);\n#define ONCE(x) do { static int n; if (!n++) g(x); } while (0)\nint f(int k) {\n\t" + one + "\n\t" + between + "\n\t" + two + "\n\treturn k;\n}\n"
	}
	for _, c := range []struct {
		name, was, is string
		mixed         bool
	}{
		{"turned round", was, two("if (!k)", tens, "else", ones, ""), true},
		{"only what is in them", was, two("if (k)", tens, "else", ones, ""), true},
		{"one gone, one new", two("if (k == 1)", ones, "if (k == 2)", tens, ""), two("if (k == 2)", tens, "if (k == 3)", "static int n; r = 7;", ""), true},
		{"other places", cases, two("if (k == 2)", ones, "if (k == 1)", ones, ""), true},
		{"both and their conditions", cases, two("if (k == 3)", tens, "if (k == 4)", "static int n; r = 7;", ""), true},
		{"in one line", "int f(int k) { int r; if (k) { " + ones + " } else { " + tens + " } return r; }", "int f(int k) { int r; if (!k) { " + tens + " } else { " + ones + " } return r; }", true},
		{"macros in other places", macros, macro("ONCE(2);", "k++;", "ONCE(1);"), true},

		{"one block", was, two("if (k)", ones+" r++;", "else", tens, ""), false},
		{"both blocks", was, two("if (k)", ones+" r++;", "else", tens+" r--;", ""), false},
		{"one initial value", was, two("if (k)", ones, "else", "static int n = 5; if (!n) n = 20; r = n * 100;", ""), false},
		{"one condition", cases, two("if (k == 1)", ones, "if (k == 7)", ones, ""), false},
		{"another part", was, "// more\n" + two("if (k)", ones, "else", tens, "r += g(r);"), false},
		{"how it is written", was, two("if ( k )", "static int n;\n\n// ten\nif (!n) n = 10; r = n;", "else", tens, ""), false},
		{"in one line, one of them", "int f(int k) { int r; if (k) { " + ones + " } else { " + tens + " } return r; }", "int f(int k) { int r; if (k) { " + ones + " } else { " + tens + " r++; } return r; }", false},
		{"between macros", macros, macro("ONCE(1);", "k += 2;", "ONCE(2);"), false},
		{"one macro", macros, macro("ONCE(1);", "k++;", "ONCE(3);"), false},
		{"constants", "int f(int k) { if (k) { static const int n = 1; return *(&n); } static const int n = 2; return *(&n); }", "int f(int k) { if (!k) { static const int n = 2; return *(&n); } static const int n = 1; return *(&n); }", false},
	} {
		for _, name := range []string{"a.c", "a.cpp"} {
			got := Changed(read(t, name, c.was), read(t, name, c.is))
			if want := []string{"blocks of f::n"}; c.mixed && !slices.Equal(got, want) || !c.mixed && len(got) > 0 {
				t.Errorf("%s, %s: %q changed", name, c.name, got)
			}
		}
	}
}
