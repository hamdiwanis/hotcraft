package apart

import (
	"strings"
	"testing"
)

func TestMark(t *testing.T) {
	const at = "# 1 \"main.cpp\"\n"
	class := func(line int, name string) Var { return Var{name, "/p/main.cpp", line, true} }
	plain := func(line int, name string) Var { return Var{name, "/p/main.cpp", line, false} }
	for _, c := range []struct {
		src  string
		vars []Var
		want string // without the added spaces, or what is wrong
	}{
		{at + "static D a(1);\nD b[2] = {a, 2};\n", []Var{class(2, "b"), class(1, "a")}, "static D a [[gnu::init_priority(7)]] (1);\nD b [[gnu::init_priority(8)]] [2] = {a, 2};\n"},
		{"D b(9);\n" + at + "# 5 \"x.h\" 1\nD b(1);\n# 2 \"main.cpp\" 2\nD b(2);\n", []Var{class(2, "b")}, "D b [[gnu::init_priority(7)]] (2);\n"},
		{at + "D bb(\"b\", 'b'), b(b2);\n", []Var{class(1, "b")}, "D bb(\"b\", 'b'), b [[gnu::init_priority(7)]] (b2);\n"},
		{at + "int n = f(1, \",\");\n", []Var{plain(1, "n")}, "int n; static ::hotcraft_box<__typeof__(n), &n> hotcraft_box_n [[gnu::init_priority(7)]]  = f(1, \",\");\n"},
		{at + "int A::n = f(1);\nint B::n = f(2);\n", []Var{plain(1, "n"), plain(2, "n")}, "int A::n; static ::hotcraft_box<__typeof__(n), &n> hotcraft_box_n [[gnu::init_priority(7)]]  = f(1);\n" +
			"int B::n; static ::hotcraft_box<__typeof__(n), &n> hotcraft_box_n_2 [[gnu::init_priority(8)]]  = f(2);\n"},
		{at + "int n;\nD d(&n);\n", []Var{plain(1, "n"), class(2, "d")}, "int n;\nD d [[gnu::init_priority(7)]] (&n);\n"},
		{at + "int n = f(1), m = f(2);\n", []Var{plain(1, "n")}, "n is declared together with others"},
		{at + "int (*n)(int) = f();\n", []Var{plain(1, "n")}, "n isn't a simple variable"},
		{at + "int n[2] = {f(1), 2};\n", []Var{plain(1, "n")}, "n isn't a simple variable"},
		{at + "static auto n = f(1);\n", []Var{class(1, "n")}, "static hotcraft_plain<__typeof__( f(1))>::type n [[gnu::init_priority(7)]]  = f(1);\n"},
		{at + "static auto n = f([] { return 1; });\n", []Var{class(1, "n")}, "the type of n is auto"},
		{at + "int m = 1;\n", []Var{plain(1, "n")}, "/p/main.cpp:1 doesn't have n"},
	} {
		got, err := Mark(c.src, "/p", c.vars, 7)
		if err != nil {
			got = err.Error()
		}
		if !strings.HasSuffix(got, c.want) {
			t.Errorf("%s\ngot  %s\nwant %s", c.src, strings.TrimPrefix(got, box), c.want)
		}
	}
}
