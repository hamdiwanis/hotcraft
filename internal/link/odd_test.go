package link

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func object(t *testing.T, cc []string, src string) *obj.File {
	t.Helper()
	args := []string{"-g", "-w", "-O0", "-fno-inline", "-fno-jump-tables", "-ffunction-sections", "-fdata-sections", "-fPIC"}
	out, err := compiled("a.c", src, slices.Concat(cc, args)...)
	if err != nil {
		t.Fatal(err)
	}
	f, err := obj.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// compilers returns commands by the system they compile for.
func compilers() map[string][][]string {
	out := map[string][][]string{runtime.GOOS: {{cmp.Or(os.Getenv("CC"), "cc")}}}
	if _, err := exec.LookPath("clang"); err == nil && runtime.GOOS == "linux" {
		out["linux"] = append(out["linux"], []string{"clang"})
		out["darwin"] = [][]string{{"clang", "-target", "arm64-apple-macos13"}}
	}
	return out
}

// hostJump is the size of the jump that hcc writes over an old function here.
func hostJump() uint64 {
	if runtime.GOARCH == "arm64" {
		return 4
	}
	return 5
}

func started(goos string, files map[string]*obj.File) *Program {
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{},
		Page: 4096, Code: 1 << 20, CodeEnd: 2 << 20, DataAt: 2 << 20, DataEnd: 3 << 20, JumpSize: hostJump()}
	if goos == "darwin" {
		p.JumpSize, p.Sizeless = 4, true
	}
	p.Lookup = func(name string) (uint64, error) {
		if strings.TrimLeft(name, "_") == "rand" {
			return 9 << 20, nil
		}
		return 0, nil
	}
	at := uint64(4096)
	for _, src := range []string{"a.c", "b.c"} {
		f := files[src]
		if f == nil {
			continue
		}
		where := map[*obj.Atom]uint64{}
		for _, a := range f.Atoms {
			at = align(at, 4096) + 16
			where[a] = at
			at += a.Size
		}
		for _, d := range f.Defs {
			if n := cmp.Or(d.Raw, d.Name); d.Atom != nil && (!d.Weak || p.Globals[n] == nil) {
				size := d.Atom.Size
				if strings.HasPrefix(n, "asm_") {
					size = 0
				}
				p.table(src, d.Global)[n] = &Known{Addr: where[d.Atom] + d.Off, Size: size, Picks: d.Picks}
			}
		}
		p.Baseline(src, f)
	}
	return p
}

type edit struct {
	name, a, b string // what a.c and b.c were
	file       string
	text       string   // what one of them becomes
	refused    string   // why
	patched    []string // functions
	elf        bool
}

func TestOdd(t *testing.T) {
	const (
		interp   = "int f(int n) { static void *K ops[] = {&&a, &&b}; MORE goto *ops[n]; a: return 1; b: return 2; }\n"
		warned   = "int f(void) { MORE { static int n; n++; } { static int n; n += 2; } return 0; }\n"
		pick     = "static int one(void) { return 1; } static int two(void) { return 2; }\nstatic void *pick(void) { return ONE; }\nint chosen(void) __attribute__((ifunc(\"pick\")));\n"
		alias    = "int one(void) { return 1; } int two(void) { return 2; }\nint name(void) __attribute__((alias(\"ONE\")));\n"
		places   = "__attribute__((section(\".text.hot\"))) int one(void) { return 1; }\n__attribute__((section(\".text.hot\"))) int two(void) { return TWO; }\n"
		vars     = "__attribute__((section(\".data.mine\"))) int x = 1;\n__attribute__((section(\".data.mine\"))) int y = Y;\n"
		collects = "struct cmd { int a, b; }; static const struct cmd c __attribute__((section(\"__cmds\"), used)) = {1, 2};\n" +
			"int f(void) { return 1; } int g(void) { return 3; }\ntypedef int call(void); static call *const h __attribute__((section(\"hooks\"), used)) = f;\n"
		both = "static inline __attribute__((always_inline)) int next(void) { static int n = 5; return ++n; }\nint f(void) { MORE return next(); } int g(void) { return next(); }\n"
	)
	with := strings.NewReplacer
	small := "too small"
	if hostJump() == 4 {
		small = "" // a jump is as large as the smallest function
	}
	for _, e := range []edit{
		{name: "weak function, now also a strong one", a: "__attribute__((weak)) int hook(void) { return 1; }", b: "int b;", file: "b.c", text: "int hook(void) { return 2; }", patched: []string{"hook"}},
		{name: "weak function that isn't used", a: "__attribute__((weak)) int hook(void) { return 1; }", b: "int hook(void) { return 2; }", file: "a.c", text: "__attribute__((weak)) int hook(void) { return 3; }"},
		{name: "two strong functions", a: "int f(void) { return 1; }", b: "int b;", file: "b.c", text: "int f(void) { return 2; }", refused: "f is in a.c and in b.c"},
		{name: "defines what was weakly undefined", a: "extern int maybe(void) __attribute__((weak)); int f(void) { return maybe ? maybe() : 0; }", b: "int b;", file: "b.c", text: "int maybe(void) { return 2; }", refused: "the program was linked without"},
		{name: "defines it as weak too", a: "extern int maybe(void) __attribute__((weak)); int f(void) { return maybe ? maybe() : 0; }", b: "int b;", file: "b.c", text: "__attribute__((weak)) int maybe(void) { return 2; }", refused: "the program was linked without"},
		{name: "weak copy of a library's function", a: "int rand(void); int f(void) { return rand(); }", b: "int b;", file: "b.c", text: "__attribute__((weak)) int rand(void) { return 2; }", refused: "the one of a library"},
		{name: "template that a library has too", a: "int _Z3getv(void); int f(void) { return _Z3getv(); }", b: "int b;", file: "b.c", text: "__attribute__((weak)) int _Z3getv(void) { return 2; }"},
		{name: "defines a library's function", a: "int rand(void); int f(void) { return rand(); }", b: "int b;", file: "b.c", text: "int rand(void) { return 2; }", refused: "the one of a library"},
		{name: "wrapped function", a: "int f(void) { return 1; }", b: "int f(void); int __real_f(void); int __wrap_f(void) { return 2; } int g(void) { return f(); }", file: "b.c", text: "int f(void); int __real_f(void); int __wrap_f(void) { return 2; } int g(void) { return f() + 1; }", refused: "--wrap", elf: true},
		{name: "labels in the same place", a: with("K", "", "MORE", "n = !n;").Replace(interp), file: "a.c", text: with("K", "", "MORE", "n = ~n;").Replace(interp), patched: []string{"f"}},
		{name: "labels elsewhere", a: with("K", "", "MORE", "").Replace(interp), file: "a.c", text: with("K", "", "MORE", "n = ~n;").Replace(interp), patched: []string{"f"}},
		{name: "constant labels", a: with("K", "const", "MORE", "n = !n;").Replace(interp), file: "a.c", text: with("K", "const", "MORE", "n = ~n;").Replace(interp), patched: []string{"f"}},
		{name: "labels put into memory by code", a: "int f(int n) { static void *to; if (!to) to = n ? &&a : &&b; goto *to; a: return n; b: return 1; }", file: "a.c", text: "int f(int n) { static void *to; if (!to) to = n ? &&a : &&b; goto *to; a: return n; b: return 2; }", refused: "labels"},
		{name: "one more static in front", a: strings.Replace(warned, "MORE", "", 1), file: "a.c", text: strings.Replace(warned, "MORE", "{ static int n; n += 3; }", 1), refused: "several static variables"},
		{name: "a second static in front", a: "int f(void) { static int n = 1; return ++n; }\n", file: "a.c", text: "int f(void) { { static int n = 1; n += 2; } static int n = 1; return ++n; }\n", refused: "several static variables"},
		{name: "another static in front", a: strings.Replace(warned, "MORE", "", 1), file: "a.c", text: strings.Replace(warned, "MORE", "{ static int m; m += 3; }", 1), patched: []string{"f"}},
		{name: "static of an inline function", a: strings.Replace(both, "MORE", "", 1), file: "a.c", text: strings.Replace(both, "MORE", "static int m, k; m += ++k;", 1), patched: []string{"f"}},

		{name: "constructor function", a: "int n; __attribute__((constructor)) void start(void) { n = 1; } __attribute__((destructor)) void end(void) { n = 1; }", file: "a.c", text: "int n; __attribute__((constructor)) void start(void) { n = 2; } __attribute__((destructor)) void end(void) { n = 1; }", refused: "constructor function"},

		{name: "ifunc", a: strings.Replace(pick, "ONE", "one", 1), file: "a.c", text: strings.Replace(pick, "ONE", "two", 1), refused: "picks|pick", elf: true},
		{name: "calls an ifunc", a: strings.Replace(pick, "ONE", "one", 1), b: "int chosen(void); int f(void) { return chosen(); }", file: "b.c", text: "int chosen(void); int f(void) { return chosen() + 1; }", refused: "chosen is one of several", elf: true},
		{name: "calls an ifunc of its file", a: strings.Replace(pick, "ONE", "one", 1) + "int f(void) { return chosen(); }", file: "a.c", text: strings.Replace(pick, "ONE", "one", 1) + "int f(void) { return chosen() + 1; }", refused: "chosen is one of several", elf: true},
		{name: "alias", a: strings.Replace(alias, "ONE", "one", 1), file: "a.c", text: strings.Replace(alias, "ONE", "two", 1), refused: "alias", elf: true},
		{name: "alias that is a function now", a: strings.Replace(alias, "ONE", "one", 1), file: "a.c", text: "int one(void) { return 1; } int two(void) { return 2; }\nint name(void) { return 3; }", refused: "alias", elf: true},
		{name: "second function of a section", a: strings.Replace(places, "TWO", "2", 1), file: "a.c", text: strings.Replace(places, "TWO", "3", 1), refused: "several functions", elf: true},
		{name: "second variable of a section", a: strings.Replace(vars, "Y", "2", 1), file: "a.c", text: strings.Replace(vars, "Y", "3", 1), elf: true},
		{name: "variable between others", a: strings.Replace(vars, "Y", "2", 1), file: "a.c", text: "__attribute__((section(\".data.mine\"))) int z = 1;\n" + strings.Replace(vars, "Y", "2", 1), refused: "several variables", elf: true},
		{name: "constant that the linker collects", a: collects, file: "a.c", text: strings.Replace(collects, "{1, 2}", "{5, 2}", 1), refused: "what the linker collects", elf: true},
		{name: "constant that the linker collects, and a function", a: collects, file: "a.c", text: with("{1, 2}", "{5, 2}", "return 1", "return 2").Replace(collects), refused: "what the linker collects", elf: true},
		{name: "function next to what the linker collects", a: collects, file: "a.c", text: strings.Replace(collects, "return 1", "return 2", 1), patched: []string{"f"}, elf: true},
		{name: "small assembly", a: "__asm__(\".globl asm_f\\nasm_f: nop\\nret\\n\");", file: "a.c", text: "__asm__(\".globl asm_f\\nasm_f: ret\\nnop\\n\");", refused: small, elf: true, patched: []string{"asm_f"}},
		{name: "alignment", a: "int x = 3;", file: "a.c", text: "__attribute__((aligned(256))) int x = 3;", refused: "multiple of 256", elf: true},
	} {
		for goos, cc := range compilers() {
			if goos == "darwin" && e.elf {
				continue
			}
			for _, cc := range cc {
				t.Run(e.name+"/"+cc[0]+" "+goos, func(t *testing.T) {
					t.Parallel()
					e.check(t, goos, cc)
				})
			}
		}
	}
}

func (e edit) check(t *testing.T, goos string, cc []string) {
	p := started(goos, map[string]*obj.File{"a.c": object(t, cc, e.a), "b.c": object(t, cc, e.b)})
	l, err := p.Link([]Change{{Source: e.file, New: object(t, cc, e.text)}})
	var re *Restart
	switch {
	case err != nil && !errors.As(err, &re):
		t.Fatal(err)
	case e.refused != "":
		if re == nil || !slices.ContainsFunc(strings.Split(e.refused, "|"), func(s string) bool { return strings.Contains(re.Error(), s) }) {
			t.Fatalf("%v, want %q", err, e.refused)
		}
		return
	case err != nil:
		t.Fatal(err)
	}
	var got []string
	for _, n := range l.Names() {
		got = append(got, strings.TrimPrefix(n, "_"))
	}
	if !slices.Equal(got, e.patched) {
		t.Errorf("patched %q, want %q", got, e.patched)
	}
	if strings.Contains(e.name, "labels") {
		for at := 0; at+8 <= len(l.Data); at += 8 {
			if v := le.Uint64(l.Data[at:]); v >= 4096 && v < 1<<20 {
				t.Errorf("a label is in the old code, at %#x", v)
			}
		}
		if len(l.Data) < 16 {
			t.Error("no new table of labels")
		}
		if len(l.Kept) > 0 {
			t.Errorf("kept %q", l.Kept)
		}
	}
	if e.name == "static of an inline function" {
		l.Commit()
		if n := len(slices.Collect(func(yield func(string) bool) {
			for n := range p.Locals["a.c"] {
				if strings.Contains(n, "n@") {
					yield(n)
				}
			}
		})); n > 1 {
			t.Errorf("a new copy of n: %v", p.Locals["a.c"])
		}
	}
}

func TestMerged(t *testing.T) {
	t.Parallel()
	for goos, cc := range compilers() {
		f := func(n string) *obj.File {
			return object(t, cc[0], "int f(void) { return "+n+"; }\nint g(void) { return 1; }")
		}
		for also, refused := range map[string]bool{"": false, "g": true, "f.localalias": false, "f in b.c": true} {
			p := started(goos, map[string]*obj.File{"a.c": f("1")})
			for n, k := range p.Globals {
				if strings.TrimPrefix(n, "_") == "f" && also != "" {
					k.Also = []string{strings.TrimSuffix(n, "f") + also}
				}
			}
			_, err := p.Link([]Change{{Source: "a.c", New: f("2")}})
			if got := err != nil && strings.Contains(err.Error(), "have the same code in the program"); got != refused || err != nil && !refused {
				t.Errorf("%s, with %q: %v", goos, also, err)
			}
		}
	}
}

func TestKind(t *testing.T) {
	t.Parallel()
	const (
		variable = "static int x = 6; int f(void) { return ++x; }"
		constant = "static const int x = 6; const int *g(const int *p) { return p; } int f(void) { return *g(&x); }"
		thread   = "static __thread int x = 6; int f(void) { return ++x; }"
		function = "static int x(void) { return 6; } int f(void) { return x(); }"
		none     = "int f(void) { return 6; }"
	)
	for goos, ccs := range compilers() {
		for _, cc := range ccs {
			cc = append(slices.Clone(cc), "-ftls-model=initial-exec")
			c := func(src string) *obj.File { return object(t, cc, src) }
			for _, s := range []struct{ was, is, want string }{
				{constant, variable, "was a constant in the program, and is a variable now"},
				{variable, constant, ""},
				{variable, thread, "was a variable in the program, and is thread-local now"},
				{thread, variable, "was thread-local in the program, and is a variable now"},
				{variable, function, ""},
				{function, variable, ""},
			} {
				for _, steps := range [][]string{{s.is}, {none, s.is}} {
					p := started(goos, map[string]*obj.File{"a.c": c(s.was)})
					var err error
					for _, src := range steps {
						var patch *Patch
						if patch, err = p.Link([]Change{{Source: "a.c", New: c(src)}}); err == nil {
							patch.Commit()
						}
					}
					if got := fmt.Sprint(err); s.want == "" && err != nil || !strings.Contains(got, s.want) {
						t.Errorf("%s: %s: %s, want %q", cc[0], steps, got, s.want)
					}
					if s.want != "" || err != nil {
						continue
					}
					if _, err := p.Link([]Change{{Source: "a.c", New: c(s.was)}}); err != nil {
						t.Errorf("%s: back: %v", cc[0], err)
					}
				}
			}
		}
	}
}

func TestOnce(t *testing.T) {
	t.Parallel()
	const f = "struct T { T(int); int n; }; int start(int); int f() { static int a = start(1); static T t(START); static int plain = 3; return a + t.n + plain MORE; }"
	for goos, cc := range compilers() {
		for _, cc := range cc {
			t.Run(cc[0]+" "+goos, func(t *testing.T) {
				cc = append(cc, "-x", "c++")
				make := func(start, more string) *obj.File {
					return object(t, cc, strings.NewReplacer("START", start, "MORE", more).Replace(f))
				}
				p := started(goos, map[string]*obj.File{"a.c": make("1", ""), "b.c": object(t, cc, "struct T { T(int); int n; }; T::T(int n) : n(n) {} int start(int n) { return n; } namespace __cxxabiv1 { extern \"C\" { int __cxa_guard_acquire(long *) { return 1; } void __cxa_guard_release(long *) {} void __cxa_guard_abort(long *) {} int __gxx_personality_v0() { return 0; } } } extern \"C\" void _Unwind_Resume() {}")})
				for _, c := range []struct{ start, more, kept string }{{"1", "+ 1", ""}, {"2", "+ 1", "_ZZ1fvE1t"}, {"2", "", ""}, {"start(2)", "", "_ZZ1fvE1t"}} {
					l, err := p.Link([]Change{{Source: "a.c", New: make(c.start, c.more)}})
					if err != nil {
						t.Fatal(err)
					}
					l.Commit()
					if got := strings.Join(l.Kept, " "); (got == "") != (c.kept == "") || !strings.Contains(got, c.kept) {
						t.Errorf("%s %s: kept %q, want %q", c.start, c.more, got, c.kept)
					}
				}
			})
		}
	}
}

// TestPersonality has a program that was compiled without unwind information
// for a function, as nothing in it can throw. hcc's compile has some.
func TestPersonality(t *testing.T) {
	const f, ref = "struct A { A(); ~A(); }; void g(); int f() { A a; g(); return 1; }", "DW.ref.__gxx_personality_v0"
	for _, cc := range compilers()["linux"] {
		make := func(src string) *obj.File { return object(t, append(slices.Clone(cc), "-x", "c++"), src) }
		p := started("linux", map[string]*obj.File{"a.c": make(f), "b.c": make("struct A { A(); ~A(); }; A::A() {} A::~A() {} void g() {} extern \"C\" { long __stack_chk_guard; void _Unwind_Resume() {} void __stack_chk_fail() {} int __gxx_personality_v0() { return 0; } }")})
		if p.Globals[ref] == nil {
			t.Fatalf("%s: no %s", cc, ref)
		}
		delete(p.Globals, ref)
		p.Baseline("a.c", p.Objects["a.c"])
		if _, err := p.Link([]Change{{Source: "a.c", New: make(strings.Replace(f, "1", "2", 1))}}); err != nil {
			t.Errorf("%s: %v", cc, err)
		}
	}
}

func TestNewPool(t *testing.T) {
	for goos, cc := range compilers() {
		f := func(n string) *obj.File {
			return object(t, cc[0], "int data["+n+"] = {1}; int f(void) { return data[0] + "+n+"; }")
		}
		p := started(goos, map[string]*obj.File{"a.c": object(t, cc[0], "int f(void) { return 1; }")})
		change := []Change{{Source: "a.c", New: f("3000")}}
		p.CodeEnd, p.DataEnd = p.Code+8192, p.DataAt+8192
		if _, err := p.Link(change); err == nil || !strings.Contains(err.Error(), "full") {
			t.Errorf("%s: no pool: %v", goos, err)
		}
		p.NewPool = func(q *Program, need uint64) error {
			if q != p || need < 12000 || need > 20000 {
				t.Errorf("%s: %d bytes are needed", goos, need)
			}
			p.Code, p.CodeEnd, p.DataAt, p.DataEnd = 4<<20, 4<<20+need, 5<<20, 5<<20+need
			return nil
		}
		l, err := p.Link(change)
		if err != nil || l.CodeAddr != 4<<20 || l.DataAddr != 5<<20 || len(l.Redirects) != 1 || l.Redirects[0].To != 4<<20 {
			t.Errorf("%s: %+v %v", goos, l, err)
		}
		p.NewPool = func(*Program, uint64) error { return errors.New("no more") }
		p.CodeEnd = p.Code
		if _, err := p.Link(change); err == nil || err.Error() != "no more" {
			t.Errorf("%s: %v", goos, err)
		}
	}
}

// gcc puts a virtual function's thunks into its section.
func TestThunks(t *testing.T) {
	t.Parallel()
	const text = "struct B { virtual int b() { return 2; } int y; }; struct V : virtual B { int b() { return CODE; } int z; };\nV v; int f(B *p) { return p->b(); } int g() { return f(&v); }\n"
	for _, cc := range compilers()["linux"] {
		make := func(code string, more ...string) *obj.File {
			return object(t, slices.Concat(cc, []string{"-x", "c++", "-fno-stack-protector"}), strings.NewReplacer(append(more, "CODE", code)...).Replace(text))
		}
		lib := "extern \"C\" { void *_ZTVN10__cxxabiv120__si_class_type_infoE[4], *_ZTVN10__cxxabiv117__class_type_infoE[4], *_ZTVN10__cxxabiv121__vmi_class_type_infoE[4]; }"
		p := started("linux", map[string]*obj.File{"a.c": make("y + z"), "b.c": object(t, slices.Concat(cc, []string{"-x", "c++"}), lib)})
		thunk := *p.Globals["_ZTv0_n24_N1V1bEv"]
		if f := p.Objects["a.c"]; !strings.Contains(cc[0], "clang") && f.Parts(f.Defs["_ZN1V1bEv"].Atom) == nil {
			t.Fatalf("%s: the thunk isn't in the section of its function", cc)
		}
		for _, code := range []string{"y * z", "y * z + y * z * 3 + z * y * 7 + z % 3 + y % 5 + z / 7 + y / 9 + y * z * y * z * y * z", "1"} {
			l, err := p.Link([]Change{{Source: "a.c", New: make(code)}})
			if err != nil {
				t.Fatalf("%s: %s: %v", cc, code, err)
			}
			if !slices.Equal(l.Names(), []string{"_ZN1V1bEv"}) || len(l.Kept) > 0 {
				t.Errorf("%s: %s: %q, kept %q", cc, code, l.Names(), l.Kept)
			}
			l.Commit()
		}
		if k := p.Globals["_ZTv0_n24_N1V1bEv"]; k.Addr != thunk.Addr {
			t.Errorf("%s: the thunk went from %#x to %#x", cc, thunk.Addr, k.Addr)
		}
		if runtime.GOARCH == "amd64" && !strings.Contains(cc[0], "clang") {
			with := func(option string) *obj.File {
				return object(t, slices.Concat(cc, []string{"-x", "c++", "-fno-stack-protector", "-fcf-protection=" + option}), strings.NewReplacer("CODE", "1", "V v; ", "", "return f(&v);", "V v; return f(&v);").Replace(text))
			}
			p := started("linux", map[string]*obj.File{"a.c": with("none"), "b.c": p.Objects["b.c"]})
			if _, err := p.Link([]Change{{Source: "a.c", New: with("full")}}); err == nil || !strings.Contains(err.Error(), "has several functions, and one of them changed") {
				t.Errorf("%s: the thunk starts with another instruction: %v", cc, err)
			}
		}
		l, err := p.Link([]Change{{Source: "a.c", New: make("1", "return f(&v);", "struct W : V { int w; } w; return f(&w);")}})
		if err != nil {
			t.Fatalf("%s: a new class: %v", cc, err)
		}
		if !strings.Contains(string(l.Data), string(le.AppendUint64(nil, thunk.Addr))) {
			t.Errorf("%s: the new class doesn't use the thunk", cc)
		}
		out, err := compiled("a.c", strings.Replace(text, "CODE", "y + z", 1), slices.Concat(cc, []string{"-x", "c++", "-O2", "-ffunction-sections", "-fPIC"})...)
		if err != nil {
			t.Fatal(err)
		}
		f, err := obj.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := f.Thunks(f.Defs["_ZN1V1bEv"].Atom); ok {
			t.Errorf("%s: a thunk with the code of its function", cc)
		}
	}
}

func TestTentative(t *testing.T) {
	t.Parallel()
	const a, b = "int f(void) { return 1; }", "int g(void) { return 1; }"
	for goos, ccs := range compilers() {
		for _, cc := range ccs {
			make := func(src string) *obj.File { return object(t, append(slices.Clone(cc), "-fcommon"), src) }
			name := func(n string) string { return map[bool]string{true: "_"}[goos == "darwin"] + n }
			p := started(goos, map[string]*obj.File{"a.c": make(a), "b.c": make(b)})
			l, err := p.Link([]Change{
				{Source: "a.c", New: make("int fresh, big[2], *pa = big; int f(void) { return fresh + *pa; }")},
				{Source: "b.c", New: make("int fresh, big[9], *pb = big, small[2]; int g(void) { return fresh + *pb + small[1]; }")},
			})
			if err != nil {
				t.Fatalf("%s: %v", cc, err)
			}
			l.Commit()
			l.Keep()
			big := p.Globals[name("big")]
			for _, n := range []string{"pa", "pb"} {
				if got := le.Uint64(l.Data[p.Globals[name(n)].Addr-l.DataAddr:]); got != big.Addr || big.Size != 36 {
					t.Errorf("%s: %s points to %#x, not to %+v", cc, n, got, big)
				}
			}
			for _, c := range []struct{ a, refused string }{
				{"int fresh, big[2], *pa = big; int g(void); int f(void) { return fresh + *pa + 1; }", ""},
				{"int fresh, big[2], *pa = big, small[1]; int f(void) { return fresh + *pa + small[0]; }", ""},
				{"int fresh, big[2], *pa = big, small[99]; int f(void) { return fresh + *pa; }", "size of"},
				{"int fresh = 5, big[2], *pa = big; int f(void) { return fresh + *pa; }", ""},
				{"int fresh, big[2], *pa = big, g; int f(void) { return fresh + *pa; }", "only one of them"},
			} {
				_, err := p.Link([]Change{{Source: "a.c", New: make(c.a)}})
				if (err == nil) != (c.refused == "") || err != nil && !strings.Contains(err.Error(), c.refused) {
					t.Errorf("%s: %s: %v, want %q", cc, c.a, err, c.refused)
				}
			}
		}
	}
}

func TestModel(t *testing.T) {
	t.Parallel()
	const text, got = "static int n; int f(void) { return n; }", 7 << 40
	for _, cc := range compilers()["linux"] {
		if runtime.GOARCH != "amd64" {
			break // compilers have no large model with -fPIC there
		}
		make := func(src string) *obj.File { return object(t, append(slices.Clone(cc), "-mcmodel=large"), src) }
		p := started("linux", map[string]*obj.File{"a.c": make(text)})
		change := []Change{{Source: "a.c", New: make("extern int rand(void); static int n, *at = &n; int f(void) { return n + *at + rand(); }")}}
		if _, err := p.Link(change); err == nil || !strings.Contains(err.Error(), "_GLOBAL_OFFSET_TABLE_") {
			t.Errorf("%s: a program without a table: %v", cc, err)
		}
		p.Globals["_GLOBAL_OFFSET_TABLE_"] = &Known{Addr: got}
		l, err := p.Link(change)
		if err != nil {
			t.Fatalf("%s: %v", cc, err)
		}
		has := func(v uint64) bool { return strings.Contains(string(l.Code), string(le.AppendUint64(nil, v))) }
		if n := p.Locals["a.c"]["n"].Addr; !has(n - got) {
			t.Errorf("%s: no distance to n: %x", cc, l.Code)
		}
	}
	const size = "int n; int f(void) { __asm__(\".pushsection .text.f; .reloc ., TYPE, n; .quad 0; .popsection\"); return 1; }"
	types, number := [2]string{"R_X86_64_SIZE32", "R_X86_64_SIZE64"}, "33"
	if runtime.GOARCH == "arm64" {
		types, number = [2]string{"R_AARCH64_MOVW_UABS_G2", "R_AARCH64_MOVW_UABS_G3"}, "269"
	}
	for _, cc := range compilers()["linux"] {
		make := func(as string) *obj.File { return object(t, cc, strings.Replace(size, "TYPE", as, 1)) }
		p := started("linux", map[string]*obj.File{"a.c": make(types[0])})
		if _, err := p.Link([]Change{{Source: "a.c", New: make(types[1])}}); err == nil || !strings.Contains(err.Error(), "f uses something that hotcraft can't link (relocation type "+number+")") {
			t.Errorf("%s: %v", cc, err)
		}
	}
}

func TestAlign(t *testing.T) {
	t.Parallel()
	const text = "int f(void) { return 1; } int g(void) { return 1; }"
	for goos, ccs := range compilers() {
		for _, cc := range ccs {
			p := started(goos, map[string]*obj.File{"a.c": object(t, cc, text)})
			pools := 0
			p.NewPool = func(_ *Program, need uint64) error {
				pools++
				p.Code, p.CodeEnd, p.DataAt, p.DataEnd = 4<<20, 4<<20+need, 5<<20+4096, 5<<20+4096+need
				return nil
			}
			for _, src := range []string{
				"static int n; int f(void) { return ++n; } int g(void) { return 1; }",
				"static int n; int f(void) { return ++n; } static __attribute__((aligned(128))) char line[3]; static __attribute__((aligned(16384))) char big[5000] = {1}; __attribute__((aligned(64))) int g(void) { return ++line[1] + ++big[1]; }",
				"static int n; int f(void) { return ++n; } static __attribute__((aligned(128))) char line[3]; static __attribute__((aligned(16384))) char big[5000] = {1}; static __attribute__((aligned(1 << 20))) char huge[2 << 20]; int g(void) { return ++line[1] + ++big[1] + ++huge[1]; }",
			} {
				l, err := p.Link([]Change{{Source: "a.c", New: object(t, cc, src)}})
				if err != nil {
					t.Fatalf("%s: %v", cc, err)
				}
				l.Spend()
				l.Commit()
				p.DataAt = p.DataEnd - 64
			}
			if pools > 2 {
				t.Errorf("%s: %d times new memory", cc, pools)
			}
			for n, to := range map[string]uint64{"line": 128, "big": 16384, "huge": 1 << 20} {
				k := p.table("a.c", false)[map[bool]string{true: "_"}[goos == "darwin"]+n]
				if k == nil || k.Addr%to != 0 || k.Addr < 2<<20 {
					t.Errorf("%s: %s is at %+v", cc, n, k)
				}
			}
		}
	}
}

func TestUnread(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("x86-64")
	}
	const text = "static int n; int f(void) { __asm__(\".byte 0x06\"); n = 1; return 1; }"
	edit{a: text, file: "a.c", text: strings.Replace(text, "return 1", "return 2", 1), refused: "f has an instruction that hotcraft doesn't know"}.check(t, "linux", compilers()["linux"][0])
}

// A static of such a function has a name with a dot, and labels of the
// compiler begin with an l.
func TestStaticsOnMacOS(t *testing.T) {
	cc := compilers()["darwin"]
	if cc == nil {
		t.Skip("no clang")
	}
	for _, name := range []string{"loop", "log_x", "Later", "walk"} {
		src := "int " + name + "(void) { static int count = 5; return count++ + 0; }"
		p := started("darwin", map[string]*obj.File{"a.c": object(t, cc[0], src)})
		had := len(p.Locals["a.c"])
		l := p.live(t, Change{Source: "a.c", New: object(t, cc[0], strings.Replace(src, "+ 0", "+ 1", 1))})
		if symbols(l.Names()) != name || had != 1 || len(p.Locals["a.c"]) != 1 || uint64(len(l.Data)) != l.UnwindLen {
			t.Errorf("%s: patched %q, %d variables and then %d, %d bytes of new data", name, l.Names(), had, len(p.Locals["a.c"]), uint64(len(l.Data))-l.UnwindLen)
		}
	}
	p := started("darwin", map[string]*obj.File{"a.c": object(t, cc[0], "int f(void) { return 1; } __asm__(\".text\\n_f.cold.1: ret\\n\");")})
	if n := len(p.parts("a.c", "_f")); n != 1 {
		t.Errorf("f has %d parts", n)
	}
}

func TestUnknownUnwindInformation(t *testing.T) {
	cc := compilers()["darwin"]
	if cc == nil {
		t.Skip("no clang")
	}
	const text = "int g(void); int f(void) { return g() + 1; }"
	for flag, refused := range map[string]string{"-fomit-frame-pointer": "", "-mbranch-protection=pac-ret+b-key": "can't read the unwind information of _f"} {
		e := edit{a: text, b: "int g(void) { return 2; }", file: "a.c", text: strings.Replace(text, "1", "2", 1), refused: refused, patched: []string{"f"}}
		e.check(t, "darwin", append(slices.Clone(cc[0]), flag))
	}
}

// Which functions use a static changes with an edit; the one that it is in
// doesn't.
func TestStaticsOfOtherFunctions(t *testing.T) {
	const inline = "static inline __attribute__((always_inline)) int next(void) { static int n = 5; { static int n = 1; ++n; } return ++n; }\n"
	const one, two = inline + "int f(void) { return next(); } int g(void) { return 7; }\n", inline + "int f(void) { return next(); } int g(void) { return next(); }\n"
	const nested = "int f(void) { static int n = 5; int in(int k) { return k + 1; } n = in(n); return n; }\n"
	for goos, all := range compilers() {
		for _, cc := range all {
			for _, c := range [][2]string{{one, two}, {two, one}, {nested, strings.Replace(nested, "return k", "n++; return k", 1)}} {
				if _, err := compiled("a.c", c[0], cc...); err != nil && c[0] == nested {
					continue // only gcc has such functions
				}
				p := started(goos, map[string]*obj.File{"a.c": object(t, cc, c[0])})
				had := slices.Sorted(maps.Keys(p.Locals["a.c"]))
				l := p.live(t, Change{Source: "a.c", New: object(t, cc, c[1])})
				if got := slices.Sorted(maps.Keys(p.Locals["a.c"])); len(l.Fresh) > 0 || !slices.Equal(got, had) || !strings.Contains(strings.Join(had, " "), "n") {
					t.Errorf("%s: new variables %q, %q and then %q", cc, l.Fresh, had, got)
				}
			}
		}
	}
}

func TestInitials(t *testing.T) {
	t.Parallel()
	for goos, cc := range compilers() {
		for _, cc := range cc {
			t.Run(cc[0]+" "+goos, func(t *testing.T) {
				t.Parallel()
				const old = "int a = 1, b = 2, z; static int c = 3; __thread int t = 4; int f(void) { static int s = 5; return ++c + ++s + z; }"
				for from, c := range map[string]struct{ to, want string }{
					"a = 1":    {"a = 7", "a"},
					"c = 3":    {"c = 7", "c"},
					"z;":       {"z = 7;", "z"},
					"t = 4":    {"t = 7", "t"},
					"return":   {"return 1 +", ""},
					", b = 2,": {",", ""},
				} {
					got := Initials(object(t, cc, old), object(t, cc, strings.Replace(old, from, c.to, 1)))
					if s := strings.TrimLeft(strings.Join(got, " "), "_"); s != c.want {
						t.Errorf("%s: %q, want %q", c.to, got, c.want)
					}
				}
			})
		}
	}
}

func TestKept(t *testing.T) {
	const text = "int n = 4; static __thread int t = 4; int f(void) { return ++t + ++n; }"
	for goos, cc := range compilers() {
		for _, cc := range cc {
			p := started(goos, map[string]*obj.File{"a.c": object(t, cc, text)})
			l, err := p.Link([]Change{{Source: "a.c", New: object(t, cc, strings.ReplaceAll(text, "4", "7"))}})
			if err != nil {
				t.Fatal(err)
			}
			var kept []string
			for _, n := range l.Kept {
				kept = append(kept, strings.TrimPrefix(n, "_"))
			}
			if slices.Sort(kept); !slices.Equal(kept, []string{"n", "t"}) {
				t.Errorf("%s: kept %q", goos, kept)
			}
		}
	}
}
