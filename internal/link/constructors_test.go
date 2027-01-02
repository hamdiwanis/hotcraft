package link

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// build returns the object of a C++ source. Nothing is run.
func build(t *testing.T, src string) *obj.File {
	t.Helper()
	return builtBy(t, cmp.Or(os.Getenv("CXX"), "c++"), src)
}

func builtBy(t *testing.T, cxx, src string) *obj.File {
	t.Helper()
	dir := t.TempDir()
	e := compdb.Entry{Dir: dir, Source: filepath.Join(dir, "a.cpp"), Args: []string{cxx, "-std=c++17"}}
	if err := os.WriteFile(e.Source, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	args := e.Command(filepath.Join(dir, "a.o"), filepath.Join(dir, "a.d"))
	if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	f, err := obj.Open(filepath.Join(dir, "a.o"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// linked returns one that was linked from the file, at made up addresses.
func linked(f *obj.File) *Program {
	const code, data = 0x10000000, 0x18000000
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{},
		Lookup: func(string) (uint64, error) { return code - 0x1000, nil },
		Module: Module{Thread: func(name string) (uint64, uint64, error) {
			return 0, 0, fmt.Errorf("the program has no thread-local variable %s", name)
		}},
		Page: 4096, Code: code, CodeEnd: data, DataAt: data, DataEnd: data + 0x1000000, JumpSize: hostJump(), Sizeless: runtime.GOOS == "darwin"}
	at := uint64(0x11000)
	for _, a := range f.Atoms {
		for _, n := range a.Names {
			name := n.Name
			if n.Raw != "" {
				name = n.Raw
			}
			p.table("a.cpp", n.Global)[name] = &Known{Addr: at, Size: a.Size}
		}
		at += align(a.Size, 16) + 64
	}
	p.Globals["__dso_handle"] = &Known{Addr: at}
	p.Globals["__mh_execute_header"] = &Known{Addr: 0x10000}
	p.Baseline("a.cpp", f)
	return p
}

func TestNewGlobals(t *testing.T) {
	t.Parallel()
	const before = `
#include <cstdlib>
#include <ostream>
#include <string>
#include <thread>
#include <vector>
int hits;
extern int elsewhere;
int touch() { return ++hits; }
int deep() { return touch(); }
int twice(int n) { return n * 2; }
int compare(const void *, const void *) { return touch(); }
struct Base { virtual ~Base() {} virtual int act() { return 0; } };
struct Child : Base { int act() override { return touch(); } };
struct Buffer : std::streambuf { int overflow(int) override { return touch(); } };
struct Button { std::string name; int (*press)(); Button(const char *name, int (*press)()) : name(name), press(press) {} };
struct Value { int n; Value(int n) : n(n) {} ~Value() { touch(); } };
struct Plain { std::string text; Plain(int n) : text(std::to_string(n)) {} ~Plain() {} };
int order[] = {2, 1}, fixed[] = {2, 1};
void turn() { order[0]++; }
// NEW
`
	old := build(t, before)
	for _, c := range []struct{ new, why string }{
		{"static Value v(twice(4));", ""},
		{"static Plain v[2] = {1, 2};", ""},
		{"std::vector<Plain> v{1, 2}; static size_t n = v.size();", ""},
		{"static Child child; static Base *base = new Child;", ""},
		{"static Button ok(\"ok\", touch);", ""},
		{"static int (*const table[])() = {touch, deep}; static const auto *first = new Button(\"first\", table[0]);", ""},
		{"int lib = elsewhere;", ""},
		{"static Value v(deep());", "v can't be set up while the program runs: it uses hits"},
		{"static Value v(order[0]);", "it uses order"},
		{"static Value v(fixed[0]);", ""},
		{"std::vector<Value> v{1, 2};", "it uses hits"}, // destroys the values it copies
		{"static int n = (new Child)->act();", "it uses hits"},
		{"static int n = (std::qsort(new int[2]{2, 1}, 2, sizeof(int), compare), 1);", "it uses hits"},
		{"static std::thread worker(touch);", "it uses hits"},
		{"static Buffer buffer; static std::ostream out(&buffer);", "it uses hits"},
		{"static int n = Button(\"now\", touch).press();", "it uses hits"},
	} {
		src := strings.Replace(before, "// NEW", c.new, 1)
		p, err := linked(old).Link([]Change{{Source: "a.cpp", New: build(t, src)}})
		var re *Restart
		switch {
		case err != nil && !errors.As(err, &re):
			t.Errorf("%s: %v", c.new, err)
		case c.why == "" && (err != nil || len(p.Inits) == 0):
			t.Errorf("%s: %v", c.new, err)
		case c.why != "" && (err == nil || !strings.Contains(strings.ReplaceAll(err.Error(), "it uses "+prefix(), "it uses "), c.why)):
			t.Errorf("%s: %v, want %s", c.new, err, c.why)
		}
	}
}

// A new global was set up, but its save didn't go live.
func TestIdleAfterSetUp(t *testing.T) {
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := linked(builtBy(t, cxx, "int f() { return 1; }\n"))
		c := Change{Source: "a.cpp", New: builtBy(t, cxx, "extern \"C\" int getpid();\nstatic int (*held)() = (getpid(), +[] { return 7; });\nint unused() { return 2; }\nint f() { return held(); }\n")}
		for range 2 {
			patch, err := p.Link([]Change{c})
			if err != nil {
				t.Fatal(err)
			}
			if len(patch.Idle) != 1 || !strings.Contains(patch.Idle[0], "unused") {
				t.Errorf("idle: %q", patch.Idle)
			}
			patch.Spend()
			patch.Keep()
		}
	})
}

func TestIdleThreadLocal(t *testing.T) {
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := linked(builtBy(t, cxx, "int f() { return 1; }\n"))
		patch, err := p.Link([]Change{{Source: "a.cpp", New: builtBy(t, cxx, "extern \"C\" int getpid();\nthread_local int made = getpid();\nint unused() { return made; }\nint f() { return 2; }\n")}})
		if err != nil {
			t.Fatal(err)
		}
		if len(patch.Idle) != 1 || !strings.Contains(patch.Idle[0], "unused") {
			t.Errorf("idle: %q", patch.Idle)
		}
	})
}

// The code that came with it is in the program, and can change again.
func TestCodeAfterSetUp(t *testing.T) {
	old := build(t, "int f() { return 1; }\n")
	p := linked(old)
	pool := p.Code
	p.Read = func(addr, n uint64) []byte {
		if addr >= pool {
			return nil // the program's file doesn't have it
		}
		return bytes.Repeat([]byte{0x90}, int(n))
	}
	c := func(n int) Change {
		return Change{Source: "a.cpp", New: build(t, fmt.Sprintf("extern \"C\" int getpid();\nstatic int now = getpid();\nint more() { return now + %d; }\nint f() { return more(); }\n", n))}
	}
	first, err := p.Link([]Change{c(2)})
	if err != nil {
		t.Fatal(err)
	}
	first.Spend()
	first.Keep()
	second, err := p.Link([]Change{c(3)})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Inits) != 0 || len(second.Redirects) != 2 {
		t.Errorf("%d set up, redirects %v", len(second.Inits), second.Names())
	}
}

// macOS compiles for a Mac. clang can do that everywhere, without headers.
func macOS(t *testing.T, src string) *obj.File {
	t.Helper()
	return builtFor(t, src, "arm64-apple-macos13")
}

func builtFor(t *testing.T, src, target string) *obj.File {
	t.Helper()
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
	if err := os.WriteFile(in, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("clang++", "-target", target, "-std=c++17", "-fPIC", "-ftls-model=initial-exec", "-c", in, "-o", out).CombinedOutput(); err != nil {
		t.Skipf("no clang for %s: %v\n%s", target, err, b)
	}
	f, err := obj.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestNewGlobalsOnMacOS(t *testing.T) {
	const src = "struct D { D(int); ~D(); int v; };\nstatic D a(1);\n"
	p := linked(macOS(t, src+"int f() { return a.v; }"))
	p.JumpSize = 4
	change := func(new string) (*Patch, error) { return p.Link([]Change{{Source: "a.cpp", New: macOS(t, new)}}) }
	patch, err := change("struct D { D(int); ~D(); int v; };\nstatic D x(2), xs[2] = {x, 3};\nstatic D a(1);\nint f() { return a.v + x.v + xs[1].v; }")
	if err != nil {
		t.Fatal(err)
	}
	if len(patch.Inits) != 2 || len(patch.Fresh) != 2 || len(patch.Redirects) != 1 {
		t.Errorf("%d set up %q, %d changed", len(patch.Inits), patch.Fresh, len(patch.Redirects))
	}
	if _, err := change("struct D { D(int); ~D(); int v; };\nstatic D a(2);\nint f() { return a.v; }"); err == nil {
		t.Error("a changed initial value isn't refused")
	}
}

// TestNewConstructors adds functions that only run at startup or at exit. They
// must not be patched in without a word.
func TestNewConstructors(t *testing.T) {
	t.Parallel()
	const before = "extern \"C\" void elsewhere();\nint hits;\nstatic void known() { hits++; }\nint use() { known(); return hits; }\n"
	for _, c := range []struct{ old, new, why string }{
		{"", "__attribute__((constructor)) static void early() {}", "a function that runs at startup was added: _ZL5earlyv"},
		{"", "__attribute__((constructor(200))) static void early() {}", "a function that runs at startup was added: _ZL5earlyv"},
		{"", "struct D { D(); }; static D d; __attribute__((constructor)) static void early() {}", "a function that runs at startup was added: _ZL5earlyv"},
		{"static void known()", "__attribute__((constructor)) static void known()", "a function that runs at startup was added: _ZL5knownv"},
		{"", "__attribute__((section(\".init_array\"), used)) static void (*hook)() = known;", "a function that runs at startup was added: _ZL5knownv"},
		{"", "__attribute__((section(\".init_array\"), used)) static void (*hook)() = elsewhere;", "a function that runs at startup was added: elsewhere"},
		{"", "__attribute__((section(\".preinit_array\"), used)) static void (*hook)() = known;", "a function that runs at startup was added: _ZL5knownv"},
		{"", "__attribute__((destructor)) static void late() {}", "a function that runs at exit was added: _ZL4latev"},
	} {
		if runtime.GOOS == "darwin" {
			if strings.Contains(c.new, ".preinit_array") {
				continue
			}
			c.new = strings.Replace(c.new, ".init_array", "__DATA,__mod_init_func,mod_init_funcs", 1)
			c.why = strings.Replace(c.why, "added: ", "added: _", 1)
		}
		src := before + c.new
		if c.old != "" {
			src = strings.Replace(before, c.old, c.new, 1)
		}
		src = strings.Replace(src, "return hits;", "return hits + 1;", 1)
		_, err := linked(build(t, before)).Link([]Change{{Source: "a.cpp", New: build(t, src)}})
		if err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %q", c.new, err, c.why)
		}
	}
}

func TestExitFunctions(t *testing.T) {
	const one = "int hits;\n__attribute__((destructor)) static void one() { hits++; }\n"
	const two = "__attribute__((destructor)) static void two() { hits--; }\n"
	const use = "int use() { return hits; }\n"
	for name, build := range map[string]func(*testing.T, string) *obj.File{"here": build, "macOS": macOS} {
		t.Run(name, func(t *testing.T) {
			for _, c := range []struct{ old, new, why string }{
				{one + use, one + two + use, "a function that runs at exit was added: "},
				{one + two + use, one + use, "still runs at exit"},
				{one + two + use, one + two + strings.Replace(use, "hits", "hits + 1", 1), ""},
			} {
				p := linked(build(t, c.old))
				if name == "macOS" {
					p.JumpSize = 4
				}
				_, err := p.Link([]Change{{Source: "a.cpp", New: build(t, c.new)}})
				if c.why == "" && err != nil || c.why != "" && (err == nil || !strings.Contains(err.Error(), c.why) || !strings.Contains(err.Error(), "_ZL3twov")) {
					t.Errorf("%v, want %q", err, c.why)
				}
			}
		})
	}
}

// TestSpentFunctions changes functions that only run at startup. After that, a
// change has no effect.
func TestSpentFunctions(t *testing.T) {
	const why = "changed, and it only runs at startup"
	eachCompiler(t, func(t *testing.T, cxx string) {
		for _, c := range []struct{ src, more, why string }{
			{"static int l = [] { return f(9); }();\nint use() { return l; }\n", "", why},
			{"static int deep() { return f(9); }\nstatic int load() { return deep(); }\nstatic int l = load();\nint use() { return l; }\n", "", why},
			{"static int load() { return f(9); }\nstatic int l = load();\nint use() { return l + load(); }\n", "", ""},
			{"static int load() { return f(9); }\nstatic int l = load(), (*again)() = f(1) ? load : nullptr;\nint use() { return l + again(); }\n", "", ""},
			{"static int help() { return f(9); }\n__attribute__((constructor)) static void early() { help(); }\n", "", why},
			{"static int help() { return f(9); }\n__attribute__((constructor)) static void early() { help(); }\nvoid again() { early(); }\n", "", ""},
			{"int load() { return f(9); }\nstatic int l = load();\nint use() { return l; }\n", "", ""},
			{"static int unused() { return f(9); }\nstatic int l = f(1);\nint use() { return l + (0 && unused()); }\n", "", ""},
			{"static int l = [] { return f(9); }();\nstatic int m = f(2);\nint use() { return l; }\n", "static int o = f(3);\n", "needs a restart"}, // gcc has them all in one function
		} {
			src := "int f(int);\n" + c.src
			p := linked(compileWith(t, cxx, src))
			changes := []Change{{Source: "a.cpp", New: compileWith(t, cxx, strings.Replace(src, "f(9)", "f(8)", 1)+c.more)}}
			if why := p.Match(changes); why != nil {
				t.Errorf("%s%q", src, why)
				continue
			}
			_, err := p.Link(changes)
			if c.why == "" && err != nil || c.why != "" && (err == nil || !strings.Contains(err.Error(), c.why)) {
				t.Errorf("%s%v, want %q", src, err, c.why)
			}
		}
	})
}

// A new global can use a function that only set up globals before.
func TestSpentFunctionAgain(t *testing.T) {
	eachCompiler(t, func(t *testing.T, cxx string) {
		const src = "struct D { D(int); int v; };\nint f(int);\nstatic int load() { return f(9); }\nstatic D l __attribute__((init_priority(500))) = load();\n"
		p := linked(compileWith(t, cxx, src))
		patch, err := p.Link([]Change{{Source: "a.cpp", New: compileWith(t, cxx, strings.Replace(src, "f(9)", "f(8)", 1)+"static D m __attribute__((init_priority(600))) = load();\n")}})
		if err != nil || len(patch.Inits) != 1 {
			t.Errorf("%+v, %v", patch, err)
		}
	})
}

// clang can compile a function of the library in another way after an edit
// elsewhere. Only the library's own does the same as before.
func TestNewGlobalsWithOtherLibraryCode(t *testing.T) {
	const source = `
int step(int n) __asm__("NAME");
__attribute__((weak)) int step(int n) { return n; }
int twice(int n) { return step(n) + step(n); }
int f() { return twice(1); }
`
	eachCompiler(t, func(t *testing.T, cxx string) {
		for name, why := range map[string]string{
			"_ZSt4stepi": "", "_ZNSt6vectorIiSaIiEE4stepEi": "",
			"_Z4stepi": "it uses _Z4stepi, which changed too", "_ZNSt6vectorI1ASaIS0_EE4stepEi": "which changed too",
		} {
			src := strings.Replace(source, "NAME", name, 1)
			p := linked(compileWith(t, cxx, src))
			src = strings.Replace(src, "{ return n; }", "{ int m = n; return m; }", 1) + "int fresh = twice(4);\n"
			switch l, err := p.Link([]Change{{Source: "a.cpp", New: compileWith(t, cxx, src)}}); {
			case why == "" && (err != nil || len(l.Inits) != 1 || len(l.Redirects) != 1):
				t.Errorf("%s: %+v, %v", name, l, err)
			case why != "" && (err == nil || !strings.Contains(err.Error(), why)):
				t.Errorf("%s: %v, want %s", name, err, why)
			}
		}
	})
}

func TestIndirect(t *testing.T) {
	for _, c := range []struct {
		code string
		kind obj.RelocKind
		want bool
	}{
		{"\x8a\x45\xff\x24\x01\xc3", 0, false}, // mov -1(%rbp), %al; and $1, %al
		{"\xff\xd0\xc3", 0, true},
		{"\xff\x65\xf8", 0, true},
		{"\xff\x15\x00\x00\x00\x00\xc3", obj.GOTPCRel32, false},
		{"\xff\x15\x00\x00\x00\x00\xc3", obj.PCRel32, true},
		{"\x06", 0, true},
	} {
		a := &obj.Atom{Data: []byte(c.code), Relocs: []obj.Reloc{{Off: 2, Kind: c.kind}}}
		if got := indirect(a, false); got != c.want {
			t.Errorf("%x: %v", c.code, got)
		}
	}
}
