package obj

import (
	"strings"
	"testing"
)

// Where a function's exceptions go isn't in its code, and clang numbers the
// tables that hold it.
func TestExceptionTables(t *testing.T) {
	const code = "struct A {}; struct B {}; struct D { ~D(); }; int g(int);\nMORE\nint f(int n) NO { TRY }\n"
	print := func(more, no, try string) string {
		f := compile(t, ".cpp", strings.NewReplacer("MORE", more, "NO", no, "TRY", try).Replace(code), "-O0")
		for n := range f.Defs {
			if strings.Contains(n, "except_table") {
				t.Errorf("%s has a name", n)
			}
		}
		return f.Fingerprint(f.Defs["_Z1fi"].Atom)
	}
	const catch, call = "D d; try { return g(n); } catch (A) { return 1; }", "return g(n);"
	for _, c := range []struct {
		what, more, no, try, now string
		same                     bool
	}{
		{"a table before it", "int e(int n) { D d; return g(n); }", "", catch, catch, true},
		{"another type", "", "", catch, strings.Replace(catch, "(A)", "(B)", 1), false},
		{"noexcept", "", "noexcept", call, call, false},
		{"noexcept and a destructor", "", "noexcept", "D d; " + call, "D d; " + call, false},
	} {
		if same := print("", "", c.try) == print(c.more, c.no, c.now); same != c.same {
			t.Errorf("%s: the same is %v", c.what, same)
		}
	}
}

func TestShared(t *testing.T) {
	for s, want := range map[string]bool{
		".rodata":                 true,
		".rodata.str1.1":          true,
		".rodata.cst8":            true,
		".rodata._Z4wordv.str1.8": true, // gcc: first used in word()
		".rodata._Z4wordv.cst16":  true,
		".rodata._ZL5table":       false, // one variable
		".rodata.str":             false, // variables with such names
		".rodata.cst":             false,
		".data.rel.ro.local":      false,
		".rodata._ZZ4mainE4str1":  false,
	} {
		if got := (&Atom{Section: s}).shared(); got != want {
			t.Errorf("%s: %v", s, got)
		}
	}
}

func TestFingerprintConstructor(t *testing.T) {
	const text = "int three();\ntemplate <class T> struct S { S() : n(three()) {} T n; };\nstatic S<int> s;\nint f() { BODY }\nint g() { return s.n; }\n"
	var keys []string
	for _, body := range []string{"S<int> a; return a.n;", "return 1;"} {
		f := compile(t, ".cpp", strings.Replace(text, "BODY", body, 1), "-O0", "-ffunction-sections")
		fns, ok := f.Starts()
		if !ok || len(fns) != 1 {
			t.Fatalf("%d startup functions", len(fns))
		}
		keys = append(keys, f.StartKey(fns[0]))
	}
	if keys[0] != keys[1] {
		t.Error("another function changes how s is set up")
	}
}
