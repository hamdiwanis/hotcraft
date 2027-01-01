package image

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/mac"
)

func elfOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("ELF only")
	}
}

func build(t *testing.T, dir, src string, args ...string) {
	t.Helper()
	if src != "" {
		if err := os.WriteFile(filepath.Join(dir, "a.c"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	cmd := exec.Command(cc, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

const librarySource = `
int pick(int x) {
	switch (x) {
	case 1: return 11; case 2: return 7; case 3: return 5; case 4: return 3;
	case 5: return 13; case 6: return 17; case 7: return 1; case 8: return 2;
	}
	return 0;
}
extern int theirs; extern int call(int); extern __thread int their_tls;
int ours = 1; __thread int our_tls; static __thread int own_tls;
__attribute__((visibility("hidden"))) int hidden = 2;
static int own(int x) { return x + own_tls; }
int name(void) { return WHERE[0]; }
int work(int x) { return own(x) + call(ours) + theirs + their_tls + our_tls + hidden; }
`

func TestLibrary(t *testing.T) {
	elfOnly(t)
	dir := t.TempDir()
	build(t, dir, librarySource, "-O0", "-g", "-fPIC", `-DWHERE="a"`, "-shared", "-o", "lib.so", "a.c")
	im, err := Open(filepath.Join(dir, "lib.so"))
	if err != nil {
		t.Fatal(err)
	}
	l := im.Library
	for n, want := range map[string]bool{"ours": true, "work": true, "hidden": false, "own": false, "theirs": false} {
		if l.Names[n] != want || l.Exports[n] != want {
			t.Errorf("%s: known to others %v, replaceable %v, want %v", n, l.Names[n], l.Exports[n], want)
		}
	}
	for _, n := range []string{"theirs", "call"} {
		if l.Slots[n] == 0 {
			t.Errorf("no place for the address of %s", n)
		}
	}
	for _, n := range []string{"their_tls", "our_tls"} {
		if l.Threads[n] == 0 && l.Found[n] == 0 {
			t.Errorf("no place for the module of %s", n)
		}
	}
	if l.Symbolic || l.StaticTLS {
		t.Errorf("symbolic %v, static thread-locals %v", l.Symbolic, l.StaticTLS)
	}
	if units, _ := im.Find(filepath.Join(dir, "a.c")); len(units) != 1 || im.Locals(units[0])["own"].Addr == 0 || !im.Globals["our_tls"].TLS {
		t.Errorf("units %v", units)
	}

	build(t, dir, "", "-O0", "-fPIC", `-DWHERE="a"`, "-ftls-model=initial-exec", "-Wl,-Bsymbolic", "-shared", "-s", "-o", "lib.so", "a.c")
	if _, err := Open(filepath.Join(dir, "lib.so")); err == nil {
		t.Error("a stripped library was read")
	}
	l = Stripped(filepath.Join(dir, "lib.so")).Library
	if !l.Symbolic || !l.StaticTLS || !l.Names["work"] || l.Names["own"] || l.Exports["work"] {
		t.Errorf("a stripped library: %+v", l)
	}
}

func TestMadeFrom(t *testing.T) {
	elfOnly(t)
	dir := t.TempDir()
	for _, v := range []string{"a", "b"} {
		build(t, dir, librarySource, "-O0", "-g", "-fPIC", `-DWHERE="`+v+`"`, "-c", "-o", v+".o", "a.c")
		build(t, dir, "", "-shared", "-o", v+".so", v+".o")
	}
	build(t, dir, "int work(int x) { return x; }", "-O0", "-g", "-fPIC", "-c", "-o", "c.o", "a.c")
	build(t, dir, "__attribute__((weak)) int work(int x) { return x; }", "-O0", "-g", "-fPIC", "-c", "-o", "weak.o", "a.c")
	build(t, dir, "int ours = 1;", "-O0", "-g", "-fPIC", "-c", "-o", "data.o", "a.c")
	for _, lib := range []string{"a", "b"} {
		im, err := Open(filepath.Join(dir, lib+".so"))
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range []string{"a", "b", "c", "weak", "data", "missing"} {
			if got, known := im.MadeFrom(filepath.Join(dir, o+".o"), 0); got != (o == lib) || known != (o != "data" && o != "missing") {
				t.Errorf("%s.so from %s.o: %v %v", lib, o, got, known)
			}
		}
	}
}

// The object is newer than the program, and only the end of a constant differs.
func TestMadeFromConstant(t *testing.T) {
	elfOnly(t)
	const source = `struct T { int n[30]; };
struct T table(void) { return (struct T){{1, 0, N}}; }
float number(float a) { return a * N; }
const int *wide(void) { return L"abc"; }
const char *zero(void) { return "ab\0" TEXT + 1; }
int f(int);
int jumps(int n) { switch (n) { case 0: return f(3); case 1: return f(1); case 2: return f(4); case 3: return f(1); case 4: return f(5); case 5: return f(9); } return 0; }
`
	dir := t.TempDir()
	for _, level := range []string{"-O0", "-O2", "-O3"} {
		for name, more := range map[string][]string{"a": {"-DN=3", `-DTEXT="x"`}, "b": {"-DN=7", `-DTEXT="x"`}, "c": {"-DN=3", `-DTEXT="y"`}} {
			build(t, dir, source, append(more, level, "-g", "-fPIC", "-c", "-o", name+".o", "a.c")...)
			build(t, dir, "", "-shared", "-o", name+".so", name+".o")
		}
		for _, lib := range []string{"a", "b", "c"} {
			im, err := Open(filepath.Join(dir, lib+".so"))
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range []string{"a", "b", "c"} {
				if made, known := im.MadeFrom(filepath.Join(dir, o+".o"), 0); made != (o == lib) || !known {
					t.Errorf("%s: %s.so from %s.o: %v %v", level, lib, o, made, known)
				}
			}
		}
	}
}

func TestHas(t *testing.T) {
	dir := t.TempDir()
	compile := func(name, text string, args ...string) string {
		t.Helper()
		c, out := filepath.Join(dir, name+".c"), filepath.Join(dir, name)
		if err := os.WriteFile(c, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command("cc", append([]string{"-g", "-O0", c, "-o", out}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return out
	}
	part := compile("part.o", "static int n;\nstatic int hidden(void) { return n++; }\nint part(void) { return hidden(); }\n", "-c")
	open := compile("open.o", "int open_only(void) { return 1; }\n", "-c")
	other := compile("other.o", "int other(void) { return 1; }\n", "-c")
	im, err := Open(compile("app", "int part(void);\nint open_only(void);\nint main(void) { return part() + open_only(); }\n", part, open))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		object     string
		locals     map[string]Sym
		used, lost bool
	}{
		{part, nil, true, true},
		{part, map[string]Sym{"hidden": {}}, true, false},
		{open, nil, true, false},
		{other, nil, false, false},
		{filepath.Join(dir, "none.o"), nil, false, false},
	} {
		if used, lost := im.Has(c.object, c.locals); used != c.used || lost != c.lost {
			t.Errorf("%s: %v, %v", c.object, used, lost)
		}
	}
}

func TestNewerNames(t *testing.T) {
	elfOnly(t)
	dir := t.TempDir()
	const source = `
static int work(int) __asm__(BEFORE "4workEi");
static int count __asm__(BEFORE "5countE") = 1;
static int work(int x) { return x + count; }
int main(void) { return work(1); }
`
	for before, name := range map[string]string{"_ZN12_GLOBAL__N_1": "old", "_ZN12_GLOBAL__N_1L": "new"} {
		build(t, dir, source, "-O0", "-g", `-DBEFORE="`+before+`"`, "-c", "-o", name+".o", "a.c")
		build(t, dir, "", "-o", name, name+".o")
	}
	for _, n := range []string{"old", "new"} {
		im, err := Open(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		units, _ := im.Find(filepath.Join(dir, "a.c"))
		if len(units) != 1 {
			t.Fatalf("%s: units %v", n, units)
		}
		for _, v := range []string{"_ZN12_GLOBAL__N_14workEi", "_ZN12_GLOBAL__N_15countE"} {
			if im.Locals(units[0])[v].Addr == 0 {
				t.Errorf("%s: no %s in %v", n, v, im.Locals(units[0]))
			}
		}
		for _, o := range []string{"old", "new"} {
			if made, known := im.MadeFrom(filepath.Join(dir, o+".o"), units[0]); !made || !known {
				t.Errorf("%s from %s.o: %v %v", n, o, made, known)
			}
		}
	}
}

// A linker for a Mac writes the names of the sources into the symbol table.
func TestMachONames(t *testing.T) {
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("only clang compiles for a Mac")
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.s"), filepath.Join(dir, "a.o")
	const code = `
"/src/" = 0
"_helpers.c" = 0
"/src/_a.o" = 0
_loop.count = 0
.globl _f
_f: ret
`
	if err := os.WriteFile(in, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(clang, "-target", "arm64-apple-macos13", "-c", in, "-o", out).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	table := binary.LittleEndian.Uint32(m.Symtab.LoadBytes[8:])
	for i, s := range m.Symtab.Syms {
		if kind := map[string]byte{"/src/": nSO, "_helpers.c": nSO, "/src/_a.o": nOSO, "_loop.count": nSTSYM}[s.Name]; kind != 0 {
			b[int(table)+16*i+4] = kind
		}
	}
	if err := os.WriteFile(out, b, 0o600); err != nil {
		t.Fatal(err)
	}
	im, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	units, _ := im.Find("/src/_helpers.c")
	if len(units) != 1 {
		t.Fatalf("no _helpers.c in %+v", im.units)
	}
	if _, ok := im.Locals(units[0])["_loop.count"]; !ok || im.units[units[0]].object != "/src/_a.o" {
		t.Errorf("%+v", im.units[units[0]])
	}
}

// An inline function belongs to the file whose copy the linker took.
func TestOwners(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(cmp.Or(os.Getenv("CXX"), "c++"), args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	const inline = "struct S { int n; int f() const { return n; } };\n"
	for name, text := range map[string]string{"a.cpp": inline + "int a(S *s) { return s->f(); }", "b.cpp": inline + "int a(S *); int main() { S s = {0}; return s.f() + a(&s); }"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		run("-g", "-O0", "-c", name)
	}
	for _, order := range [][]string{{"a.o", "b.o"}, {"b.o", "a.o"}} {
		run(append(order, "-o", "app")...)
		im, err := Open(filepath.Join(dir, "app"))
		if err != nil {
			t.Fatal(err)
		}
		under := ""
		if runtime.GOOS == "darwin" {
			under = "_"
		}
		unit, ok := im.Owners()[im.Globals[under+"_ZNK1S1fEv"].Addr]
		want := strings.TrimSuffix(order[0], ".o") + ".cpp"
		if !ok || runtime.GOOS == "darwin" && filepath.Base(im.units[unit].path) != want {
			t.Errorf("%v: S::f() is from unit %d, want %s", order, unit, want)
		}
	}
}
