package obj

import (
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func compile(t *testing.T, ext, text string, flags ...string) *File {
	t.Helper()
	return compileAs(t, ext, text, append(flags, "-ffunction-sections", "-fdata-sections")...)
}

func compileAs(t *testing.T, ext, text string, flags ...string) *File {
	t.Helper()
	name, def := "CC", "cc"
	if ext == ".cpp" {
		name, def = "CXX", "c++"
	}
	cc := os.Getenv(name)
	if cc == "" {
		cc = def
	}
	dir := t.TempDir()
	src, out := filepath.Join(dir, "a"+ext), filepath.Join(dir, "a.o")
	if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(cc, append(flags, "-g", "-c", src, "-o", out)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	f, err := OpenOptimised(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// def finds a function or variable by the name that it has on Linux.
func def(f *File, name string) *Sym {
	if s := f.Defs[name]; s != nil {
		return s
	}
	return f.Defs["_"+name]
}

// intel returns the options for x86-64 Linux, whose assembly a test has.
func intel(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		return nil
	}
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("only clang compiles for other systems")
	}
	t.Setenv("CC", clang)
	return []string{"-target", "x86_64-linux-gnu"}
}

func TestNothing(t *testing.T) {
	for _, ext := range []string{".c", ".cpp"} {
		if f := compile(t, ext, "extern int n;\n", "-O2"); len(f.Defs) > 0 {
			t.Error(f.Defs)
		}
	}
}

func TestLocalAlias(t *testing.T) {
	f := compile(t, ".cpp", "int count(int n) { return n ? count(n - 1) : 0; }\n", "-O0", "-fPIC")
	for _, a := range f.Atoms {
		if a.Kind == Text && a.Size > 0 && strings.TrimLeft(a.Name(), "_") != "Z5counti" {
			t.Error(a.Name())
		}
	}
}

const variables = `
int out(int);
static int used, unread, unwritten = 7;
static _Thread_local int each;
struct pair { int a, b; };
static struct pair p;
int count(int x) {
	static int n;
	n += x;
	return n;
}
int other(int x) {
	static int n;
	n -= out(x);
	return n;
}
int f(int x) {
	used += out(x);
	each += out(used);
	unread = x;
	p.b += out(each);
	return used * out(2) + unwritten + p.b;
}
int *g(int x) { return x ? &p.a : &p.b; }
typedef _Bool flag;
static flag ready;
static int set;
void h(void) {
	if (!ready) out(1);
	if (!set) out(2);
	ready = set = 1;
}
`

func TestVars(t *testing.T) {
	f := compile(t, ".c", variables, "-O2")
	for n, stored := range map[string]bool{"used": true, "each": true, "unread": false, "unwritten": false, "p": true, "ready": true, "count::n": true, "other::n": true} {
		place, ok := f.Vars[n]
		if !ok || Stored(place) != stored {
			t.Errorf("%s is %q (%v), want stored %v", n, place, ok, stored)
		}
	}
	for v, names := range map[string][]string{"count::n": {"n@count", "count.n"}, "other::n": {"n@other", "other.n"}} { // of gcc, of clang
		if s := f.Memory(v); s == nil || !slices.Contains(names, strings.TrimPrefix(s.Name, "_")) || f.Defs[s.Name] != s {
			t.Errorf("%s has the symbol %v", v, s)
		}
	}
	if s := f.Memory("ready"); s == nil {
		t.Errorf("no memory for the bool, only %s", f.Vars["ready"])
	}
	if s := f.Memory("set"); s != nil && s.Atom.Size != 4 {
		t.Errorf("an int is in %d bytes, and just as %s", s.Atom.Size, f.Vars["set"])
	}
	if !f.Funcs["f"] || f.Funcs["out"] {
		t.Errorf("functions: %v", f.Funcs)
	}
}

// Another string moves the compiler's numbers, but the names stay.
func TestNamesStay(t *testing.T) {
	const source = `
int out(int); void say(const char *);
static inline int twice(int k) { { static int n = 1; k += n += out(k); } { static int n = 2; k += n += out(k); } return k; }
void keep(int *);
int into(int k) { static int n = 3; int *p = &n; *p += out(k); { static int n = 4; int *p = &n; *p += out(k); keep(p); } keep(p); return k; }
int f(int k) { %s return twice(k); }
`
	first := map[string]byte{}
	under := ""
	if runtime.GOOS == "darwin" {
		under = "_"
	}
	for _, extra := range []string{"", `say("a"); say("b");`} {
		f, had := compile(t, ".c", fmt.Sprintf(source, extra), "-O2"), 0
		for _, a := range f.Atoms {
			if a.Kind != Data || a.Name() == "" {
				continue
			}
			if had++; extra == "" {
				first[a.Name()] = a.Data[0]
			} else if v, ok := first[a.Name()]; !ok || v != a.Data[0] {
				t.Errorf("%s has %d, before %d (%v)", a.Name(), a.Data[0], v, ok)
			}
			if numbered.MatchString(a.Name()) {
				t.Errorf("%s has the compiler's number", a.Name())
			}
		}
		if had != 4 {
			t.Errorf("%d variables", had)
		}
	}
	if a, b := first["n@twice"]+first[under+"twice.n"], first["n@twice#2"]+first[under+"twice.n@"+under+"twice"]; a != 1 || b != 2 { // of gcc, of clang
		t.Errorf("the statics are mixed up: %v", first)
	}
}

// The other system's object format says the same.
func TestOtherFormat(t *testing.T) {
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("only clang compiles for other systems")
	}
	t.Setenv("CC", clang)
	const source = variables + `
static int stored(int x) { return x + 5; }
int (*table[])(int) = {stored};
static int __attribute__((noinline)) called(int x) { return x * out(x); }
int i(int x) { return called(x) + 1; }
`
	for _, level := range []string{"-O0", "-O2"} {
		var said []string
		for _, target := range []string{"x86_64-linux-gnu", "arm64-apple-macos13"} {
			f := compile(t, ".c", source, level, "-target", target)
			same := strings.NewReplacer(" _", " ", "[_", "[", "each+0 9b", "each+0 e0") // two codes for a thread-local
			said = append(said, same.Replace(fmt.Sprint(f.Vars, f.Pointed(), f.Funcs)))
		}
		if said[0] != said[1] {
			t.Errorf("%s:\nELF    %s\nMach-O %s", level, said[0], said[1])
		}
	}
}

func TestPointed(t *testing.T) {
	f := compile(t, ".c", `
#define FN __attribute__((noinline))
void keep(int (*)(int));
extern volatile int v;
FN static int called(int x) { return x + v; }
FN static int taken(int x) { return x - v; }
FN static int stored(int x) { return x ^ v; }
FN static int both(int x) { return called(x) * v; }
static int (*const volatile table[1])(int) = {stored};
int f(int x) {
	switch (x) {
	case 0: return v;
	case 1: return called(v);
	case 2: return both(v) + 2;
	case 3: keep(taken); return 1;
	case 4: return v * 9;
	case 5: return v / 3;
	}
	return called(x) + table[0](x);
}
`, "-O2")
	got := f.Pointed()
	for n, want := range map[string]bool{"called": false, "taken": true, "stored": true, "both": false, "f": false} {
		if got[def(f, n).Name] != want {
			t.Errorf("a pointer to %s: %v, want %v", n, got[n], want)
		}
	}
	var calls []string
	for _, a := range Calls(def(f, "f").Atom) {
		calls = append(calls, strings.TrimPrefix(a.Name(), "_"))
	}
	for _, n := range []string{"called", "both"} {
		if !slices.Contains(calls, n) {
			t.Errorf("f calls %v, but not %s", calls, n)
		}
	}
	if slices.Contains(calls, "taken") || slices.Contains(calls, "stored") {
		t.Errorf("f calls %v directly", calls)
	}
}

// The start of a function that a jump goes over must not be a case of its
// switch.
func TestCases(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("only x86-64 needs this")
	}
	f := compile(t, ".c", `
extern volatile int v, w;
int f(int x) {
	switch (x) {
	case 0: return v;
	case 1: v = 5; return 3;
	case 2: w = 2; return v + 2;
	case 3: v++; return 1;
	case 4: return v * 9;
	case 5: return v / 3;
	case 6: w--; v = w; return 0;
	}
	return 0;
}
`, "-O2")
	a := def(f, "f").Atom
	cases := f.Cases(a)
	if len(cases) < 7 {
		t.Skipf("no jump table, only %v", cases)
	}
	for _, c := range cases {
		if c <= 0 || c >= int64(a.Size) {
			t.Errorf("a case at %d of %d", c, a.Size)
		}
	}
}

func TestOnlyTheCaughtTypeChanged(t *testing.T) {
	const text = `
struct A {};
struct B {};
void g();
int f() {
	try { g(); } catch (const TYPE &) { return 1; }
	return 0;
}
`
	a, b := compile(t, ".cpp", text, "-O0", "-DTYPE=A"), compile(t, ".cpp", text, "-O0", "-DTYPE=B")
	n := def(a, "_Z1fv")
	if a.Fingerprint(n.Atom) == b.Fingerprint(b.Defs[n.Name].Atom) {
		t.Error("they look the same")
	}
}

func TestUses(t *testing.T) {
	f := compile(t, ".c", `
int out(int);
static int read = 1, written, both, taken, more;
static double real, unreal;
static unsigned char small, set;
int f(int x) {
	written = x;
	both += x;
	unreal = x;
	set = x > 3;
	if (read == x || small < x || real < x) return 1;
	return more + out(read + small) + (int)real;
}
int *g(void) { more = 1; return &taken; }
`, "-O0", "-fPIC")
	for n, want := range map[string][2]bool{"read": {true, false}, "written": {false, true}, "both": {true, true}, "taken": {true, true},
		"more": {true, true}, "real": {true, false}, "unreal": {false, true}, "small": {true, false}, "set": {false, true}} {
		s := f.Memory(n)
		if s == nil {
			t.Fatalf("no %s", n)
		}
		r, w := f.Uses(s.Atom)
		if r != want[0] || w != want[1] {
			t.Errorf("%s: read %v, written %v, want %v", n, r, w, want)
		}
	}
}

// Compilers for x86-64-v3 use these for floating-point numbers.
func TestAccess(t *testing.T) {
	for code, want := range map[string]string{
		"c5fb1005":   "load",       // vmovsd
		"c57b1005":   "load",       // the same to xmm8
		"c5fb1105":   "store",      // vmovsd
		"c5fd7f05":   "store",      // vmovdqa
		"c5f92f05":   "load",       // vcomisd
		"c5f32a05":   "load",       // vcvtsi2sd
		"c5fb5805":   "load",       // vaddsd
		"c5fa7e05":   "load",       // vmovq
		"c5f97e05":   "store",      // vmovd
		"c5f9d605":   "store",      // vmovq
		"c4e1f96e05": "load",       // vmovq from memory with a long prefix
		"c4e2f1b905": "load",       // vfmadd231sd
		"c4e27d1905": "load",       // vbroadcastsd
		"c4e279f705": "load",       // shlx
		"c4e2792e05": "load store", // vmaskmovps, to memory
		"c5f89005":   "load store", // kmovw
		"f20f1005":   "load",       // movsd
		"0f9405":     "store",      // sete
	} {
		b, err := hex.DecodeString(code)
		if err != nil {
			t.Fatal(err)
		}
		load, store := access(b)
		got := strings.TrimSpace(map[bool]string{true: "load "}[load] + map[bool]string{true: "store"}[store])
		if got != want {
			t.Errorf("%s: %s, want %s", code, got, want)
		}
	}
}

// A const that is set up at the start, or has a mutable member, has a value to lose.
func TestConst(t *testing.T) {
	f := compile(t, ".cpp", `
int out(int);
typedef const int fixed;
extern "C" {
struct counter { int n; mutable int used; };
static const int table[] = {5, 3, 8, 1};
static fixed cells[2][3] = {{4, 1, 9}, {7, 3, 5}};
static const char title[] = "a title";
static const int started[] = {out(1), out(2)};
static const counter count = {1, 2};
static int plain[] = {5, 3, 8, 1};
static const char *names[] = {"a", "b"};
int f(int x) {
	count.used += out(x);
	return table[x] + cells[x][x] + title[x] + started[x] + count.used + plain[x] + *names[x];
}
}
`, "-O2")
	for n, want := range map[string]bool{"table": true, "cells": true, "title": true, "started": false, "count": false, "plain": false, "names": false} {
		name := n
		if _, ok := f.Vars[n]; !ok {
			name = fmt.Sprintf("_ZL%d%s", len(n), n) // clang's name, also in extern "C"
		}
		if place, ok := f.Vars[name]; !ok {
			t.Errorf("no %s in %v", n, f.Vars)
		} else if f.Const[name] != want {
			t.Errorf("%s at %q: const %v, want %v", n, place, f.Const[name], want)
		}
	}
}
