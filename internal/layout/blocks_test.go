package layout

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
		{"macros over several lines", macro("ONCE(\n\t\t1);", "k++;", "ONCE(\n\t\t2);"), macro("ONCE(\n\t\t2);", "k++;", "ONCE(\n\t\t1);"), true},
		{"what leads to macros", macro("if (k)\n\t\tONCE(1);", "k++;", "if (k > 5)\n\t\tONCE(1);"), macro("if (k > 5)\n\t\tONCE(1);", "k++;", "if (k)\n\t\tONCE(1);"), true},

		{"one block", was, two("if (k)", ones+" r++;", "else", tens, ""), false},
		{"both blocks", was, two("if (k)", ones+" r++;", "else", tens+" r--;", ""), false},
		{"one initial value", was, two("if (k)", ones, "else", "static int n = 5; if (!n) n = 20; r = n * 100;", ""), false},
		{"one condition", cases, two("if (k == 1)", ones, "if (k == 7)", ones, ""), false},
		{"another part", was, "// more\n" + two("if (k)", ones, "else", tens, "r += g(r);"), false},
		{"how it is written", was, two("if ( k )", "static int n;\n\n// ten\nif (!n) n = 10; r = n;", "else", tens, ""), false},
		{"in one line, one of them", "int f(int k) { int r; if (k) { " + ones + " } else { " + tens + " } return r; }", "int f(int k) { int r; if (k) { " + ones + " } else { " + tens + " r++; } return r; }", false},
		{"between macros", macros, macro("ONCE(1);", "k += 2;", "ONCE(2);"), false},
		{"macros, written in another way", macro("ONCE(\n\t\t1);", "k++;", "ONCE(\n\t\t2);"), macro("ONCE(1);", "k += 2;", "ONCE(2);"), false},
		{"one macro over several lines", macro("ONCE(\n\t\t1);", "k++;", "ONCE(\n\t\t2);"), macro("ONCE(\n\t\t1);", "k++;", "ONCE(\n\t\t3);"), false},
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

// Where the text can't be compared, a function that changed isn't clear.
func TestUnknownBlocks(t *testing.T) {
	one, two := "static int n; r = ++n;", "static int n; r = ++n * 100;"
	blocks := func(first, second string) string { return "\tif (k) {" + first + "} else {" + second + "}\n" }
	const once = "#define ONCE(x) do { static int n; if (!n++) r = x; } while (0)\n"
	inc := filepath.Join(t.TempDir(), "part.inc")
	if err := os.WriteFile(inc, []byte("static int n; r = n++;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	part := "\t{\n#include \"" + inc + "\"\n\t}\n"
	other := "int g(int k) {\n\tint r;\n" + part + blocks(one, two) + "\treturn r;\n}\n"
	f := func(rest string) string { return "int f(int k) {\n\tint r;\n" + rest + "\treturn r;\n}\n" }
	for _, c := range []struct {
		name, was, is string
		mixed         []string
	}{
		{"after one with an include", other + f(blocks(one, two)), other + f(blocks(two, one)), []string{"blocks of f::n"}},
		{"with an include", f(part + blocks(one, two)), f(part + blocks(two, one)), []string{"blocks of f::n"}},
		{"no such file", "#line 9 \"gone.y\"\n" + f(blocks(one, two)), "#line 9 \"gone.y\"\n" + f(blocks(two, one)), []string{"blocks of f::n"}},
		{"no such line", "#line 900\n" + f(blocks(one, two)), "#line 900\n" + f(blocks(two, one)), []string{"blocks of f::n"}},
		{"one line for all", "#define F " + strings.NewReplacer("\n", " ", "\t", "").Replace(f(blocks(one, two))) + "\nF\n", "#define F " + strings.NewReplacer("\n", " ", "\t", "").Replace(f(blocks(two, one))) + "\nF\n", []string{"blocks of f::n"}},
		{"only another value", f(part + "\tif (k) { static int n = 1; r = ++n; } else { static int n = 2; r = ++n; }\n"), f(part + "\tif (k) { static int n = 2; r = ++n; } else { static int n = 1; r = ++n; }\n"), []string{"blocks of f::n"}},
		{"two macros in a line", once + f("\tONCE(1); ONCE(2);\n"), once + f("\tr = 2;\n\tONCE(1); ONCE(2);\n\tr++;\n"), nil},
		{"they change places", once + f("\tONCE(1); ONCE(2);\n"), once + f("\tONCE(2); ONCE(1);\n"), []string{"blocks of f::n"}},
		{"another function", f(part+blocks(one, two)) + "int h() { return 1; }\n", "\n" + f(part+blocks(one, two)) + "int h() { return 2; }\n", nil},
	} {
		for _, name := range []string{"a.c", "a.cpp"} {
			sure := func(src string) Types {
				types, file := readWith(t, name, src)
				types.Sure(file.Does)
				return types
			}
			if got := Changed(sure(c.was), sure(c.is)); !slices.Equal(got, c.mixed) {
				t.Errorf("%s, %s: %q changed", name, c.name, got)
			}
		}
	}
}

// Compilers number the classes of one name in a function too, and with them their
// methods and what is static there.
func TestBlocksOfClasses(t *testing.T) {
	class := func(value string) string {
		return "struct S { int up() { static int n = " + value + "; return ++n; } } s; r += s.up();"
	}
	f := func(blocks ...string) string {
		return "int f(int k) {\n\tint r = 0;\n\t{\n\t\t" + strings.Join(blocks, "\n\t}\n\t{\n\t\t") + "\n\t}\n\treturn r;\n}\n"
	}
	const plain = "struct S { int n; } s = {1}; r += s.n;"
	for _, c := range []struct {
		name, was, is string
		mixed         bool
	}{
		{"changed places", f(class("1"), class("2")), f(class("2"), class("1")), true},
		{"one more", f(class("1")), f(class("2"), class("1")), true},
		{"one less", f(class("1"), class("2")), f(class("2")), true},
		{"no such file", "#line 9 \"gone.y\"\n" + f(class("1"), class("2")), "#line 9 \"gone.y\"\n" + f(class("2"), class("1")), true},
		{"one changed", f(class("1"), class("2")), f(class("1"), class("2")+" r++;"), false},
		{"the only one", f(class("1")), f(class("2") + " r++;"), false},
		{"another part", f(class("1"), class("2"), "r++;"), "\n" + f(class("1"), class("2"), "r--;"), false},
		{"without methods", f(plain, plain+" r++;"), f(plain+" r++;", plain), false},
	} {
		sure := func(src string) Types {
			types, file := readWith(t, "a.cpp", src)
			types.Sure(file.Does)
			return types
		}
		if got := Changed(sure(c.was), sure(c.is)); slices.Contains(got, "blocks of class f::S") != c.mixed || !c.mixed && len(got) > 0 {
			t.Errorf("%s: %q changed", c.name, got)
		}
	}
}
