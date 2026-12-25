package obj

import (
	"runtime"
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

// TestCopy: gcc 15 writes the path of the file that it compiles into what the
// address sanitizer runs at startup.
func TestCopy(t *testing.T) {
	const temp = "/tmp/hotcraft-1/o2/a.cpp"
	key := func(text string, copy [2]string) string {
		names := &Atom{Section: ".rodata", Kind: ROData, Data: []byte("x\x00" + text + "\x00\x00\x00y\x00")}
		start := &Atom{Kind: Text, Size: 7, Data: []byte{0x48, 0x8d, 5, 0, 0, 0, 0}, Names: []*Sym{{Name: "_GLOBAL__sub_I_a.cpp"}},
			Relocs: []Reloc{{Off: 3, Kind: PCRel32, Sym: &Sym{Atom: names}, Add: -2}}}
		f := &File{Atoms: []*Atom{names, start}, Copy: copy}
		return f.StartKey(start)
	}
	was := key("src/a.cpp", [2]string{"", "src/a.cpp"})
	if key(temp, [2]string{temp, "src/a.cpp"}) != was {
		t.Error("the path of a copy counts as a change")
	}
	if key("src/b.cpp", [2]string{temp, "src/a.cpp"}) == was || key(temp, [2]string{"", "src/a.cpp"}) == was {
		t.Error("another path doesn't count")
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

func TestFingerprintUnread(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("x86-64")
	}
	const text = `__asm__(".pushsection .rodata.str1.1,\"aMS\",@progbits,1\n.string \"abc\"\n.Ltext: .string \"TEXT\"\n.popsection");
void f(void) { __asm__("MORE\ncmpl $1000, .Ltext(%rip)"); }
void g(void) { __asm__("lea .Ltext(%rip), %rax"); }`
	for _, more := range []string{"nop", ".byte 6"} { // 6 is no instruction
		print := func(text string) string {
			f := compile(t, ".c", text, "-O0")
			a := f.Defs["f"].Atom
			if len(a.Relocs) != 1 || a.Relocs[0].Unread != (more != "nop") {
				t.Fatalf("%s: %+v", more, a.Relocs)
			}
			return f.Fingerprint(a)
		}
		with := func(s string) string { return strings.NewReplacer("MORE", more, "TEXT", s).Replace(text) }
		if print(with("one")) == print(with("two")) {
			t.Errorf("%s: it doesn't see the other text", more)
		}
	}
}
