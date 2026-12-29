package decl

import (
	"strings"
	"testing"
)

func TestLambda(t *testing.T) {
	for _, c := range []struct{ name, text, head, body string }{
		{"in a call", "void f() {\n\ton(\"a\", @[a](int x) { return x[a]; });\n}", `void f ( ) { on ( "a" ,`, "[ a ] ( int x ) { return x [ a ] ; }"},
		{"in a row", "void f() {\n\tall.push_back({\"a\", @[](int x) { return x; }});\n}", `void f ( ) { all . push_back ( { "a" ,`, "[ ] ( int x ) { return x ; }"},
		{"with comments", "void f() {\n\tif (a) // one\n\t\treturn @[=] { // two\n\t\t\treturn 1; }; }", "void f ( ) { if ( a ) return", "[ = ] { return 1 ; }"},
		{"with a result", "auto x = @[](int a[2]) mutable -> int { if (a) { return 1; } return 2; };", "auto x =", "[ ] ( int a [ 2 ] ) mutable - > int { if ( a ) { return 1 ; } return 2 ; }"},
		{"a macro", "void f() {\n\t@CMD(\"a\", n + 7)\n\tCMD(\"b\", [](int x) { return x; });\n}", "void f ( ) {", `CMD ( "a" , n + 7 )`},
		{"a macro with a semicolon", "void f() {\n\t@CMD(\"a\",\n\t\tn + 7); g();\n}", "void f ( ) {", `CMD ( "a" , n + 7 )`},
		{"a macro and the body", "void f() {\n\t@AT_END { x = 1; };\n}", "void f ( ) {", "AT_END { x = 1 ; }"},
	} {
		at := strings.Index(c.text, "@")
		text := strings.Replace(c.text, "@", "", 1)
		line, col := 1+strings.Count(text[:at], "\n"), at-strings.LastIndex(text[:at], "\n")
		if strings.HasPrefix(text[at:], "[") {
			col += strings.Index(text[at:], "]")
		}
		for _, col := range []int{col, 0} {
			head, body := Scan(text).Lambda(line, col)
			if strings.TrimSpace(head) != c.head || body != c.body {
				t.Errorf("%s, column %d: %q, %q", c.name, col, head, body)
			}
		}
	}
	const two = "a([] { x(); }); a([] { y(); });"
	if head, body := Scan(two).Lambda(1, 0); head != "" || body != "a ( [ ] { x ( ) ; } ) ; a ( [ ] { y ( ) ; }" {
		t.Errorf("two in a line: %q, %q", head, body)
	}
	if head, body := Scan(two).Lambda(3, 0); head+body != "" {
		t.Errorf("no such line: %q, %q", head, body)
	}
}
