package link

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestOnlyReads(t *testing.T) {
	t.Parallel()
	targets := [][]string{{cmp.Or(os.Getenv("CC"), "cc")}}
	if _, err := exec.LookPath("clang"); err == nil && runtime.GOOS == "linux" {
		targets = append(targets, []string{"clang", "-target", "x86_64-linux-gnu"}, []string{"clang", "-target", "aarch64-linux-gnu"}, []string{"clang", "-target", "arm64-apple-macos13"})
	}
	if _, err := exec.LookPath("aarch64-linux-gnu-gcc"); err == nil {
		targets = append(targets, []string{"aarch64-linux-gnu-gcc"})
	}
	const number, table, large = "STATIC int v = 1;", "STATIC int v[4] = {1, 2, 3, 4};", "STATIC struct S { int a; double b; char c[8]; } v = {1, 2, \"abc\"};"
	const structs = "STATIC struct P { int x, y; } v[3] = {{1, 2}, {3, 4}};"
	for _, c := range []struct {
		name, text string
		reads      bool
	}{
		{"result", number + "int f(void) { return v; }", true},
		{"sum", number + "int f(int i) { return v * i + v; }", true},
		{"into a number", number + "static int to; void f(void) { to = v; }", true},
		{"branch", number + "void g(void); void h(void); void f(void) { if (v > 3) g(); else h(); }", true},
		{"loop", number + "void g(void); void f(void) { while (v) g(); }", true},
		{"argument", number + "void g(int, int); void f(void) { g(v, v + 1); }", true},
		{"switch", number + "int f(void) { switch (v) { case 1: return 2; case 5: return 7; } return 0; }", true},
		{"both", number + "int f(int i) { return i ? v : -v; }", true},
		{"float", "STATIC float v = 1; static float to; float f(float x) { to += v; return x * v; }", true},
		{"double", "STATIC double v = 1; double f(int x) { return x < v ? v : x / v; }", true},
		{"flag", "STATIC _Bool v = 1; int f(void) { return !v; }", true},
		{"byte", "STATIC signed char v = 1; int f(void) { return v; }", true},
		{"bits", "STATIC struct { int a : 3, b : 5; } v = {1, 2}; int f(void) { return v.b; }", true},
		{"table", table + "int f(int i) { return v[i] + v[2]; }", true},
		{"bytes", "STATIC char v[8] = \"abc\"; int f(int i) { return v[i]; }", true},
		{"floats", "STATIC float v[2][2] = {{1, 2}, {3, 4}}; float f(int i, int j) { return v[i][j]; }", true},
		{"all of a table", table + "int f(void) { int s = 0; for (int i = 0; i < 4; i++) s += v[i]; return s; }", true},
		{"structs", "STATIC struct { int x; short y; } v[3] = {{1, 2}}; int f(int i) { return v[i].x + v[i].y; }", true},
		{"fields", large + "double f(int i) { return v.a + v.b + v.c[i]; }", true},

		{"pointer to an element", structs + "int f(int i) { struct P *p = &v[i]; return p->x + p->y; }", true},
		{"pointer along a table", table + "int f(void) { int s = 0; for (int *p = v; p < v + 4; p++) s += *p; return s; }", true},
		{"pointer that gets another value", structs + "int f(struct P *to) { struct P *p = &v[1]; int n = p->x; p = to; p->x = 5; return n; }", true},
		{"pointer and calls", structs + "void g(int, int); int h(void); int f(int i) { const struct P *p = v + i; if (h()) g(p->x, p->y); return h() ? p->x : 0; }", true},
		{"two pointers", structs + "int f(int i) { struct P *p = &v[i], *q = p; return p->x + q->y; }", true},
		{"pointer, and the address of another variable", structs + "void g(int *); int f(int i) { struct P *p = &v[i]; int n; g(&n); return p->x + n; }", true},
		{"copy of a struct", structs + "int f(int i) { struct P p = v[i]; p.x = 3; return p.x + p.y; }", true},
		{"value as a result", "struct T { long a; struct T *b; }; STATIC struct T v[2] = {{1}, {2}}; struct T *f(int i) { return v[i].b; }", true},
		{"handled exception", structs + "void g(void); int f(int i) { struct P *p = &v[i]; try { g(); } catch (...) { return p->y; } return p->x; }", true},
		{"cleaned up", structs + "struct C { ~C(); }; void g(void); int f(int i) { struct P *p = &v[i]; C c; g(); return p->x; }", true},

		{"address kept above the arguments", structs + "int h(void); static int same; void many(int, int, int, int, int, int, int, int, int, int, int, int, int, int); void f(void) { for (int n = 0; n < 3; n++) { struct P *p = &v[0]; same = v[1].x == n; many(n, h(), 3, 4, 5, 6, 7, 8, same, h(), p->x, v[1].y, p->y, 14); } }", true},
		{"address kept above many arguments", structs + "void many(const char *, ...); int h(void); static int same; void f(void) { for (int n = 0; n < 3; n++) { struct P *p = &v[0]; same = v[1].x == n; many(\"\", n, h(), p->x, h(), p->y, v[1].y, n > 2 ? 1 : 0, same, v[2].x); many(\"\", h(), p->x, h(), v[1].x); } }", true},

		{"set", number + "void f(void) { v = 2; }", false},
		{"set through an array with its address", structs + "int h(void); void f(void) { struct P *own[2]; struct P **at = own; own[0] = &v[0]; at[h()]->x = 5; }", false},
		{"more", number + "void f(void) { v++; }", false},
		{"added", number + "void f(int i) { v += i; }", false},
		{"shifted", number + "void f(int i) { v <<= 2; }", false},
		{"read, then set", number + "int f(void) { int was = v; v = 3; return was; }", false},
		{"set elsewhere", number + "int f(void) { return v; } void g(int i) { if (i) v = i; }", false},
		{"address as an argument", number + "void g(int *); void f(void) { g(&v); }", false},
		{"value and address as arguments", number + "void g(int, int *); void f(void) { g(v, &v); }", false},
		{"address and value as arguments", number + "void g(int *, int); void f(void) { g(&v, v); }", false},
		{"address as a result", number + "int *f(void) { return &v; }", false},
		{"read, and its address as a result", number + "static int to; int *f(void) { to = v; return &v; }", false},
		{"address as a number", number + "long f(void) { return (long)&v; }", false},
		{"address in a variable", number + "static int *p; void f(void) { p = &v; }", false},
		{"address in a local one", number + "void f(void) { int *p = &v; *p = 3; }", false},
		{"address in data", number + "int *p = &v; int f(void) { return v; }", false},
		{"address in a constant", number + "int *const p = &v; int f(void) { return v; }", false},
		{"one of two", number + "static int w; void f(int i) { *(i ? &v : &w) = 3; }", false},
		{"atomic", number + "void f(void) { __atomic_fetch_add(&v, 1, __ATOMIC_SEQ_CST); }", false},
		{"exchange", number + "int f(int i) { return __atomic_exchange_n(&v, i, __ATOMIC_SEQ_CST); }", false},
		{"compare and swap", number + "int f(int i) { return __sync_bool_compare_and_swap(&v, 1, i); }", false},
		{"assembly", number + "void f(void) { __asm__(\"\" : \"+m\"(v)); }", true}, // which has no instruction
		{"assembly with the address", number + "void f(void) { __asm__(\"\" : : \"r\"(&v)); }", true},
		{"element", table + "void f(int i) { v[i] = 2; }", false},
		{"more of an element", table + "void f(int i) { v[i]++; }", false},
		{"second element", table + "void f(void) { v[1] = 2; }", false},
		{"table as an argument", table + "void g(int *); void f(void) { g(v); }", false},
		{"rest of a table", table + "int *f(int i) { return v + i; }", false},
		{"set along a table", table + "void f(void) { for (int *p = v; p < v + 4; p++) *p = 0; }", false},
		{"set by a pointer", structs + "void f(int i) { struct P *p = &v[i]; p->x = 2; }", false},
		{"set by a pointer after a call", structs + "void g(void); void f(int i) { struct P *p = &v[i]; g(); p->x = 2; }", false},
		{"set by a second pointer", structs + "void f(int i) { struct P *p = &v[i], *q = p; q->x = 2; }", false},
		{"set by a pointer that moves", structs + "void f(int i) { struct P *p = v; p += i; p->x = 2; }", false},
		{"set in one of two cases", structs + "void f(int i) { struct P *p = 0; if (i) p = &v[i]; else return; p->x = 2; }", false},
		{"pointer as an argument", structs + "void g(struct P *); void f(int i) { struct P *p = &v[i]; g(p); }", false},
		{"pointer as a result", structs + "struct P *f(int i) { struct P *p = &v[i]; return p; }", false},
		{"pointer to the pointer", structs + "void g(struct P **); void f(int i) { struct P *p = &v[i]; g(&p); }", false},
		{"pointer in a struct", structs + "struct Q { long n; struct P *p; }; void g(struct Q *); void f(int i) { struct Q q = {1, &v[i]}; g(&q); }", false},
		{"pointer in an array", structs + "void f(int i) { struct P *p[2] = {&v[0], &v[1]}; p[i]->x = 2; }", false},
		{"pointer in a second register", structs + "struct Q { long n; struct P *p; }; struct Q f(int i) { struct Q q = {1, &v[i]}; return q; }", false},
		{"pointer in a large result", structs + "struct Q { long n[4]; struct P *p; }; struct Q f(int i) { struct Q q = {{1}, &v[i]}; return q; }", false},
		{"pointer in a copy of a struct", structs + "struct Q { long n[6]; struct P *p; }; void g(struct Q); void f(int i) { struct Q q = {{1}, &v[i]}; g(q); }", false},
		{"tenth argument", structs + "void g(int, int, int, int, int, int, int, int, int, struct P *); void f(int i) { g(1, 2, 3, 4, 5, 6, 7, 8, 9, &v[i]); }", false},
		{"argument after a gap", structs + "void g(int, int, int, int, int, int, int, int, int, __int128, struct P *); void f(int i) { struct P *p = &v[i]; g(1, 2, 3, 4, 5, 6, 7, 8, 9, i, p); }", false},
		{"ninth argument", structs + "void g(int, int, int, int, int, int, int, int, struct P *, int); int h(int); void f(int i) { struct P *p = &v[i]; g(1, 2, 3, 4, 5, 6, 7, 8, p, h(i) ? 3 : 4); }", false},
		{"variable argument", structs + "void g(int, ...); void f(int i) { g(1, &v[i]); }", false},
		{"set after an exception", structs + "void g(void); void f(int i) { struct P *p = &v[i]; try { g(); } catch (...) { p->x = 2; } }", false},
		{"set while cleaning up", structs + "struct C { struct P *p; ~C() { p->x = 2; } }; void g(void); void f(int i) { C c = {&v[i]}; g(); }", false},
		{"variable array", structs + "void f(int i, int n) { struct P *p[n]; p[i] = &v[i]; p[0]->x = 2; }", false},
		{"field", large + "void f(void) { v.c[1] = 2; }", false},
		{"field by a pointer", large + "void f(void) { struct S *s = &v; s->b = 1; }", false},
		{"bit", "STATIC struct { int a : 3, b : 5; } v = {1, 2}; void f(void) { v.b = 3; }", false},
		{"all of a struct", large + "void f(struct S *s) { v = *s; }", false},
		{"float set", "STATIC float v = 1; void f(float x) { v = x; }", false},
		{"float added", "STATIC float v = 1; void f(float x) { v += x; }", false},
	} {
		for _, static := range []string{"static", ""} {
			for _, cc := range targets {
				t.Run(strings.Join(append(cc, c.name, static), " "), func(t *testing.T) {
					dir := t.TempDir()
					src, o := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.o")
					if err := os.WriteFile(src, []byte(strings.ReplaceAll(c.text, "STATIC", static)), 0o600); err != nil {
						t.Fatal(err)
					}
					lang := "c"
					if strings.Contains(c.text, "catch") || strings.Contains(c.text, "~") {
						lang = "c++"
					}
					args := append(cc[1:len(cc):len(cc)], "-g", "-w", "-O0", "-fno-inline", "-fno-jump-tables", "-ffunction-sections", "-fdata-sections", "-fPIC", "-x", lang, "-c", src, "-o", o)
					if out, err := exec.Command(cc[0], args...).CombinedOutput(); err != nil {
						if strings.Contains(string(out), "cc1plus") {
							t.Skip("no C++ compiler")
						}
						t.Fatalf("%v\n%s", err, out)
					}
					f, err := obj.Open(o)
					if err != nil {
						t.Fatal(err)
					}
					if f.Places, _, err = layout.Places(o); err != nil {
						t.Fatal(err)
					}
					n := "v"
					if lang == "c++" && static != "" {
						n = "_ZL1v"
					}
					if f.MachO {
						n = "_" + n
					}
					v := f.Defs[n]
					if v == nil || v.Atom == nil {
						t.Fatal("no variable")
					}
					if got := onlyReads(f, func(s *obj.Sym) bool { return s.Atom == v.Atom || s.Name == n }); got != c.reads {
						t.Error(fmt.Sprintf("only reads: %v", got))
					}
				})
			}
		}
	}
}

// In Mach-O, the space between two variables counts as part of the first. In the program,
// the next variable may begin there.
func TestTunesOnlyItsOwn(t *testing.T) {
	t.Parallel()
	const text = "static int width = 3; static const char *root = \"/\"; int f(void) { return width + root[0]; }"
	for _, cc := range compilers()["darwin"] {
		for _, c := range []struct {
			room uint64
			is   string // the new text
			want string
		}{
			{8, "4", "0400000000000000"},
			{4, "4", "04000000"},
			{2, "70000", ""}, // no variable is that short: it's another one
		} {
			was, is := object(t, cc, text), object(t, cc, strings.Replace(text, "= 3", "= "+c.is, 1))
			if n := was.Defs["_width"].Atom.Size; n != 8 {
				t.Fatalf("the object file has %d bytes for it", n)
			}
			p := started("darwin", map[string]*obj.File{"a.c": was})
			p.Locals["a.c"]["_width"].Size = c.room
			patch, err := p.Link([]Change{{Source: "a.c", New: is}})
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, v := range patch.Values {
				if got = fmt.Sprintf("%x", v.Is); len(v.Was) != len(v.Is) {
					t.Errorf("%d bytes become %d", len(v.Was), len(v.Is))
				}
			}
			if got != c.want {
				t.Errorf("with %d bytes in the program: %q, want %q", c.room, got, c.want)
			}
		}
	}
}
