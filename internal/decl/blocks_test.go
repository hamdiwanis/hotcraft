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
		{"int f() {\n\tONCE(); ONCE();\n}", []int{2, 2}, nil},
	} {
		if got := Scan(c.text).Blocks(Static, "n", c.lines); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n%q, want\n%q", c.text, got, c.want)
		}
	}
}
