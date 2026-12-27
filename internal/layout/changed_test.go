package layout

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func read(t *testing.T, name, src string) Types {
	t.Helper()
	types, _ := readWith(t, name, src)
	return types
}

func readWith(t *testing.T, name, src string) (Types, *obj.File) {
	t.Helper()
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	c, o := filepath.Join(t.TempDir(), name), filepath.Join(t.TempDir(), "a.o")
	if err := os.WriteFile(c, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-g", "-ffunction-sections", "-fdata-sections", "-c", c, "-o", o).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	types, _, err := Read(o, os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	f, err := obj.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return types, f
}

func TestPointersToChangedStructs(t *testing.T) {
	const rest = `
struct holder { struct item *one, *many[4]; const struct item *const *deep; };
struct holder holder; struct item *pointer; struct item array[2];
int size(void) { return sizeof(struct item); }`
	small := read(t, "a.c", "struct item { int a; };"+rest)
	big := read(t, "a.c", "struct item { int a, b; };"+rest)
	if got, want := Changed(small, big), []string{"item"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	declared := read(t, "a.c", "struct item; struct holder { struct item *one; } holder;")
	defined := read(t, "a.c", "struct item { int a; } item; struct holder { struct item *one; } holder;")
	if got := Changed(declared, defined); len(got) > 0 {
		t.Errorf("%q changed, but only an include was added", got)
	}
}

func TestVariablesDeclaredInHeaders(t *testing.T) {
	for _, c := range []struct{ name, old, new, want string }{
		{"a.c", "extern int all[4]; int all[4];", "extern int all[8]; int all[8];", "variable all"},
		{"a.c", "extern int all[]; int all[] = {1, 2, 3};", "extern int all[]; int all[] = {1, 2, 3, 4};", "variable all"},
		{"a.cpp", "struct A { static int all[4]; }; int A::all[4];", "struct A { static int all[8]; }; int A::all[8];", "variable A::all"},
	} {
		if got := Changed(read(t, c.name, c.old), read(t, c.name, c.new)); !slices.Equal(got, []string{c.want}) {
			t.Errorf("%s: got %q, want %q", c.new, got, c.want)
		}
	}
}

func TestFunctions(t *testing.T) {
	old := read(t, "a.cpp", "struct A { int f(); static char g(); }; int A::f() { return 1; } char A::g() { return 1; } extern \"C\" int c(int a) { return a; } int same(A *a) { return 1; }")
	new := read(t, "a.cpp", "struct A { long f(); static char g(); }; long A::f() { return 1; } char A::g() { return 1; } extern \"C\" int c(int a, ...) { return a; } int same(A *b) { return 2; }")
	if got, want := Changed(old, new), []string{"function _ZN1A1fEv", "function c"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	old = read(t, "a.cpp", "static int f() { return 1; } int main() { return f() + [](int x) { return x; }(1) + [](char *) { return 1; }(nullptr); }")
	new = read(t, "a.cpp", "static long f() { return 1; } int main() { return f() + [](int x) { return x + 1L; }(1) + [](char *) { return 1; }(nullptr); }")
	if got := Changed(old, new); len(got) != 2 || got[0] != "function _ZL1fv" || !strings.HasPrefix(got[1], "function _ZZ4mainE") {
		t.Errorf("got %q", got)
	}
}

func TestPassedAlike(t *testing.T) {
	old := read(t, "a.c", "int a(int n, long m) { return 1; } int b(char c) { return 1; } int c(int n) { return 1; } long d(void) { return 1; } int e(float f) { return 1; }")
	new := read(t, "a.c", "unsigned a(unsigned n, unsigned long m) { return 1; } int b(unsigned char c) { return 1; } int c(long n) { return 1; } long long d(void) { return 1; } int e(int f) { return 1; }")
	if got, want := Changed(old, new), []string{"function b", "function c", "function e"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The program goes on calling old functions through its pointers.
func TestPointersToFunctions(t *testing.T) {
	const old = "enum M { A }; struct S { int (*one)(int n, char *s); int (*two)(enum M); int (*three)(struct S *); } s; int (*four)(int);"
	for _, c := range []struct{ old, new, want string }{
		{"int (*one)(int n", "int (*one)(double n", "S"},
		{"char *s)", "char *s, int m)", "S"},
		{"char *s)", "char *s, ...)", "S"},
		{"(*four)(int)", "(*four)(long)", "variable four"},
		{"int n, char *s", "unsigned m, const char *t", ""},
		{"{ A }", "{ B, A }", ""},
	} {
		if got := strings.Join(Changed(read(t, "a.c", old), read(t, "a.c", strings.Replace(old, c.old, c.new, 1))), " "); got != c.want {
			t.Errorf("%s: %q changed, want %q", c.new, got, c.want)
		}
	}
	const member = "struct A { int f(int); }; int (A::*m)(int);"
	if got := Changed(read(t, "a.cpp", member), read(t, "a.cpp", strings.ReplaceAll(member, "(int)", "(float)"))); !slices.Equal(got, []string{"variable m"}) {
		t.Errorf("%q changed", got)
	}
}

func TestConst(t *testing.T) {
	old := read(t, "a.c", "struct A { char *s; void *p; } a; int i; int f(char *s, void *p) { return 1; }")
	new := read(t, "a.c", "struct A { const char *s; const void *p; } a; const int i; int f(const char *restrict s, const void *p) { return 1; }")
	if got, want := Changed(old, new), []string{"variable i"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestIncomplete(t *testing.T) {
	const app = "struct App { Engine *engine; const Engine *next; int n; }; App app;\n"
	some, all := read(t, "a.cpp", "struct Engine;\n"+app), read(t, "a.cpp", "struct Engine { int power; };\n"+app)
	if c := append(Changed(some, all), Changed(all, some)...); len(c) > 0 {
		t.Errorf("a type that is known now changed %q", c)
	}
	const engine = "Engine engine;\n"
	one, two := read(t, "a.cpp", "struct Engine { int power; };\n"+app+engine), read(t, "a.cpp", "struct Engine { int power, speed; };\n"+app+engine)
	if c := Changed(one, two); !slices.Contains(c, "Engine") {
		t.Errorf("a new field changed %q", c)
	}
	other := read(t, "a.cpp", "enum Engine : char { A }; struct App { Engine engine; int n; }; App app;\n")
	wider := read(t, "a.cpp", "enum Engine : short { A }; struct App { Engine engine; int n; }; App app;\n")
	if c := Changed(other, wider); !slices.Contains(c, "App") {
		t.Errorf("a wider field changed %q", c)
	}
}
