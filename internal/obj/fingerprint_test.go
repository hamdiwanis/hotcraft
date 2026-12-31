package obj

import (
	"cmp"
	"os"
	"os/exec"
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
		return f.Fingerprint(def(f, "_Z1fi").Atom)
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

// A function that may read a constant's changed bytes counts as changed, also if
// something else refers to the middle of the constant.
func TestReadsConstants(t *testing.T) {
	const texts = `int sum(const char *, int);
int all(void) { return sum("abc\0" "WORD", 9); }
const char *middle(void) { return "abc\0" "WORD" + 4; }
int before(int c) { return "abc\0" "WORD"[c - 'a']; }
const char *other(void) { return "other"; }
int number(void) { return 5; }
`
	const wide = `const int *all(void) { return L"abcdeWORD"; }
const int *middle(void) { return L"abcdeWORD" + 2; }
const int *other(void) { return L"other"; }
`
	const table = `struct T { int n[30]; };
struct T all(void) { return (struct T){{1, 2, 3, 0, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, WORD, 21}}; }
int f(int);
int jumps(int n) { switch (n) { case 0: return f(3); case 1: return f(1); case 2: return f(4); case 3: return f(1); case 4: return f(5); case 5: return f(9); } return 0; }
double other(double d) { return d * 1.5; }
`
	const floats = `struct C { float c[4]; };
void all(struct C *x) { x->c[0] *= 0.5f; x->c[1] *= 0.25f; x->c[2] *= 0.125f; x->c[3] *= WORD; }
float middle(float a) { return a * WORD; }
float other(float a) { return a * 9.5f; }
`
	const loop = `void f(float *);
void all(void) { float v[16] = {1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, WORD}; f(v); }
double other(double a) { return a * 9.5; }
`
	for _, c := range []struct {
		name, text, was, now string
		changed, same        []string
	}{
		{"a string with a zero in it", texts, "defg", "dxyz", []string{"all", "middle", "before"}, []string{"other", "number"}},
		{"a longer string", texts, "defg", "defgh", []string{"all", "middle", "before"}, []string{"other", "number"}},
		{"a wide string", wide, "xyz", "xyw", []string{"all", "middle"}, []string{"other"}},
		{"a table", table, "20", "22", []string{"all"}, []string{"jumps", "other"}},
		{"a vector", floats, "3.0f", "7.0f", []string{"all", "middle"}, []string{"other"}},
		{"a long vector", loop, "16", "17", []string{"all"}, []string{"other"}},
	} {
		for _, flags := range constantFlags(t) {
			print := func(word string) map[string]string {
				f := compile(t, ".c", strings.ReplaceAll(c.text, "WORD", word), append(flags, "-w")...)
				if flags[0] == "-O0" {
					var err error
					if f, err = Open(f.Path); err != nil {
						t.Fatal(err)
					}
				}
				out := map[string]string{}
				for _, n := range append(c.changed, c.same...) {
					out[n] = f.Fingerprint(def(f, n).Atom)
				}
				return out
			}
			was, now := print(c.was), print(c.now)
			for _, n := range c.changed {
				if was[n] == now[n] {
					t.Errorf("%s, %v: %s has the same fingerprint", c.name, flags, n)
				}
			}
			for _, n := range c.same {
				if was[n] != now[n] {
					t.Errorf("%s, %v: %s has another fingerprint", c.name, flags, n)
				}
			}
		}
	}
}

func isClang(t *testing.T) bool {
	b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(b), "clang")
}

func constantFlags(t *testing.T) (all [][]string) {
	add := func(more ...string) {
		all = append(all, append([]string{"-O0"}, more...))
		for _, o := range []string{"-O1", "-O2", "-O3"} {
			all = append(all, append([]string{o, "-fno-inline"}, more...))
		}
	}
	merge := "-fmerge-constants" // as hcc has it for gcc
	if isClang(t) {
		merge = "-fPIC"
		add("-fPIC")
		add("-target", "arm64-apple-macos13")
		add("-target", "aarch64-linux-gnu")
	} else {
		add("-fmerge-constants", "-fPIC")
		add("-fmerge-all-constants", "-fPIC")
	}
	if runtime.GOARCH == "amd64" {
		for _, arch := range []string{"-mavx2", "-mavx512f"} {
			all = append(all, []string{"-O3", arch, "-mfma"})
		}
	}
	return append(all, []string{"-O0", "-fPIC", merge, "-fsanitize=address"})
}

// TestCopy: gcc 15 writes the path of the file that it compiles into what the
// address sanitizer runs at startup.
func TestCopy(t *testing.T) {
	const temp = "/tmp/hotcraft-1/o2/a.cpp"
	key := func(text string, copy [2]string) string {
		names := &Atom{Section: ".rodata.str1.8", Kind: ROData, EntSize: 1, Strings: true, Data: []byte("x\x00" + text + "\x00\x00\x00y\x00")}
		start := &Atom{Kind: Text, Size: 7, Data: []byte{0x48, 0x8d, 5, 0, 0, 0, 0}, Names: []*Sym{{Name: "_GLOBAL__sub_I_a.cpp"}},
			Relocs: []Reloc{{Off: 3, Kind: PCRel32, Sym: &Sym{Atom: names, Off: 2}, Add: -4}}}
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
			a := def(f, "f").Atom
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

func TestFingerprintTypeName(t *testing.T) {
	const text = "struct A { virtual ~A() {} virtual int n() { return 1; } }; int f() { A a; return a.n(); }\n"
	print := func(more string) string {
		f := compile(t, ".cpp", text+more, "-O0")
		return f.Fingerprint(def(f, "_ZTS1A").Atom)
	}
	if print("") != print("struct B { long n[9] = {5}; }; B b() { return {}; }") {
		t.Error("another constant changes the name of a type")
	}
}
