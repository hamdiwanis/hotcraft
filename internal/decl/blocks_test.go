package decl

import (
	"reflect"
	"testing"
)

func TestBlocks(t *testing.T) {
	for _, c := range []struct {
		text  string
		lines []int
		want  []Block
	}{
		{"int f(int k) {\n\tif (k) { // one\n\t\tstatic int n;\n\t\tg(\"a;{\");\n\t} else {\n\t\tstatic int n = 5;\n\t}\n}", []int{3, 6},
			[]Block{{"if ( k ) { ", "{ static int n ; g ( \"a;{\" ) ;"}, {"else { ", "{ static int n = 5 ;"}}},
		{"int f(int k) { if (k) { static int n; } else { static int n = 5; } }", []int{1, 1},
			[]Block{{"if ( k ) { ", "{ static int n ;"}, {"else { ", "{ static int n = 5 ;"}}},
		{"int f() {\n\twhile (x) {\n\t\tfor (int i = 0; i < 3; i++) {\n\t\t\tif (i) {\n\t\t\t\tstatic int n;\n}}\n\t\tswitch (y) { case 1: {\nthread_local int m, n;\n}}}}", []int{5, 8},
			[]Block{{"for ( int i = 0 ; i < 3 ; i + + ) { if ( i ) { ", "{ static int n ;"}, {"switch ( y ) { case 1 : { ", "{ thread_local int m , n ;"}}},
		{"int f() {\n\tstatic int n;\n\tif (++n) {\n\t\tstatic int n;\n\t}\n\treturn n;\n}", []int{2, 4},
			[]Block{{"", "{ static int n ; return n ;"}, {"if ( + + n ) { ", "{ static int n ;"}}},
		{"int f() {\n\tONCE(\"a\");\n\tg();\n\tONCE(\"b\");\n}", []int{2, 4}, []Block{{"", `ONCE ( "a" ) ;`}, {"", `ONCE ( "b" ) ;`}}},
		{"int f() {}", []int{2}, nil},
		{"int f() {\n\tONCE(\n\t\t\"a\",\n\t\t1);\n\tif (k)\n\t\tONCE(\"b\") << 2\n\t\t\t<< 3;\n\tg();\n}", []int{2, 6},
			[]Block{{"", `ONCE ( "a" , 1 ) ;`}, {"if ( k )", `ONCE ( "b" ) < < 2 < < 3 ;`}}},
		{"int f() {\n\tONCE(\n\t\t1)\n\tONCE(\n\t\t2)\n\tg();\n\tcase 1:\n\t\tONCE(3);\n}", []int{2, 4, 8}, []Block{{"", "ONCE ( 1 )"}, {"", "ONCE ( 2 )"}, {"case 1 :", "ONCE ( 3 ) ;"}}},
		{"#define N static int n;\n#define ONCE() { \\\n\tN }\nint f() {\n\tONCE(); ONCE();\n}", []int{5, 5},
			[]Block{{"", "ONCE ( ) ; ONCE ( ) ; # ONCE ( ) { \\ N } # N static int n ;"}, {"", "ONCE ( ) ; ONCE ( ) ; # ONCE ( ) { \\ N } # N static int n ;"}}},
	} {
		if got := Scan(c.text).Blocks(Static, "n", c.lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n%q, want\n%q", c.text, got, c.want)
		}
	}
}

func TestBefore(t *testing.T) {
	const text = "int f(int k) {\n\tif (k) {\n\t\tg(); auto a = [] { return 1; };\n\t}\n\tfor (int i = 0; i < 2; i++) h(\"one\",\n\t\t[] {});\n}\nauto b = [] {};\n"
	for _, c := range []struct {
		line, col int
		want      string
	}{
		{3, 17, "int f ( int k ) { if ( k ) { auto a ="},
		{3, 0, "int f ( int k ) { if ( k ) { "},
		{6, 3, "int f ( int k ) { for ( int i = 0 ; i < 2 ; i + + ) h ( \"one\" ,"},
		{8, 10, "auto b ="},
		{90, 1, ""},
	} {
		if got := Scan(text).Before(c.line, c.col); got != c.want {
			t.Errorf("%d:%d: %q, want %q", c.line, c.col, got, c.want)
		}
	}
}
