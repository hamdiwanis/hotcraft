package link

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// under is what macOS puts before each name.
func under() string {
	if runtime.GOOS == "darwin" {
		return "_"
	}
	return ""
}

func TestTwins(t *testing.T) {
	const timer = "struct Timer { int left = 0; int stop() { return 1; } };\n"
	const one, two, three = timer + "int f() { return Timer().stop(); }\n", "struct Timer { int stop() { return 2; } };\nint g() { return Timer().stop(); }\n", timer + "int g() { return Timer().stop(); }\n"
	refused := "a.cpp each have a function " + under() + "_ZN5Timer4stopEv, and the program has only one of them. Give one of them another name"
	eachCompiler(t, func(t *testing.T, cxx string) {
		header := filepath.Join(t.TempDir(), "timer.h")
		if err := os.WriteFile(header, []byte("#pragma once\ninline int stop() { return MODE; }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		shared := func(mode, name string) string {
			return "#define MODE " + mode + "\n#include \"" + header + "\"\nint " + name + "() { return stop(); }\n"
		}
		file := func(src string) *obj.File {
			f := compileWith(t, cxx, src)
			var err error
			if f.Places, _, err = layout.Places(f.Path); err != nil {
				t.Fatal(err)
			}
			return f
		}
		for _, e := range []struct {
			name, a, b string
			nowA, nowB string
			refused    string
			patched    string
		}{
			{name: "one of two alike", a: one, b: three, nowB: strings.Replace(three, "return 1", "return 3", 1), refused: refused},
			{name: "both alike", a: one, b: three, nowA: strings.Replace(one, "return 1", "return 3", 1), nowB: strings.Replace(three, "return 1", "return 3", 1), patched: "ZN5Timer4stopEv"},
			{name: "both, not alike", a: one, b: three, nowA: strings.Replace(one, "return 1", "return 3", 1), nowB: strings.Replace(three, "return 1", "return 4", 1), refused: refused},
			{name: "one becomes like the other", a: one, b: two, nowA: strings.Replace(one, "return 1", "return 2", 1), patched: "ZN5Timer4stopEv"},
			{name: "the other becomes like the one", a: one, b: two, nowB: strings.Replace(two, "return 2", "return 1", 1), patched: "ZN5Timer4stopEv"},
			{name: "a new one", a: one, b: "int g() { return 1; }\n", nowB: two, refused: refused},
			{name: "a new one, alike", a: one, b: "int g() { return 1; }\n", nowB: three, patched: "Z1gv"},
			{name: "another function", a: one, b: two, nowB: strings.Replace(two, "return Timer", "return 1 + Timer", 1), patched: "Z1gv"},
			{name: "one that isn't weak", a: "int hook() { return 1; }\n", b: "__attribute__((weak)) int hook() { return 2; }\nint g() { return 1; }\n", nowB: "__attribute__((weak)) int hook() { return 3; }\nint g() { return 1; }\n"},
			{name: "one header", a: shared("1", "f"), b: shared("2", "g"), nowB: shared("3", "g"), patched: "Z4stopv"},
		} {
			t.Run(e.name, func(t *testing.T) {
				a, b := file(e.a), file(e.b)
				p := started(runtime.GOOS, map[string]*obj.File{"a.c": a, "b.c": b})
				p.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
				var changes []Change
				for src, text := range map[string]string{"a.c": e.nowA, "b.c": e.nowB} {
					if text != "" {
						changes = append(changes, Change{Source: src, New: file(text)})
					}
				}
				if e.refused != "" {
					p.fails(t, e.refused, changes...)
				} else if l := p.goes(t, changes...); symbols(l.Names()) != e.patched {
					t.Errorf("patched %q", l.Names())
				}
			})
		}
	})
}

// The loader would have a program and a library use one copy, but not all
// libraries.
func TestRivals(t *testing.T) {
	t.Parallel()
	timer := func(n string) string { return "struct Timer { int stop() { return " + n + "; } };\n" }
	const calls = "int g() { return Timer().stop(); }\n"
	hidden, shut := `struct __attribute__((visibility("hidden"))) Timer`, `struct __attribute__((visibility("protected"))) Timer`
	was, now := timer("1")+calls, timer("2")+calls
	refused := " each have a function " + under() + "_ZN5Timer4stopEv, and a new build would use only one of them, also in "
	dir := t.TempDir()
	header := func(folder, n string) string {
		p := filepath.Join(dir, folder, "timer.h")
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte(timer(n)), 0o600)); err != nil {
			t.Fatal(err)
		}
		return "#include \"" + p + "\"\n" + calls
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		for _, e := range []struct {
			name     string
			a, b     string // what the program has, and the library
			nowA     string
			nowB     string
			in       Scope
			exports  bool
			odd      bool
			binds    bool
			why      string
			noSymbol bool   // on macOS
			of       string // the library's source, or ""
		}{
			{name: "new in a library", a: was, b: "int g() { return 1; }\n", nowB: now, in: Linked, why: refused},
			{name: "new in the program", a: "int g() { return 1; }\n", b: was, nowA: now, in: Linked, why: refused},
			{name: "changed in a library", a: was, b: was, nowB: now, in: Linked, why: refused},
			{name: "new in both", a: "int g() { return 1; }\n", b: "int g() { return 1; }\n", nowA: was, nowB: now, in: Linked, why: refused},
			{name: "sources of one name", a: was, b: "int g() { return 1; }\n", nowB: now, in: Linked, of: "/y/a.c", why: refused},
			{name: "alike", a: was, b: "int g() { return 1; }\n", nowB: was, in: Linked},
			{name: "another function", a: was, b: now, nowB: timer("2") + "int g() { return Timer().stop() + 1; }\n", in: Linked},
			{name: "dlopen", a: was, b: "int g() { return 1; }\n", nowB: now, in: Opened},
			{name: "dlopen, and the program exports", a: was, b: "int g() { return 1; }\n", nowB: now, in: Opened, exports: true, why: refused},
			{name: "-Bsymbolic", a: was, b: "int g() { return 1; }\n", nowB: now, in: Linked, odd: true},
			{name: "-Bsymbolic-functions", a: was, b: "int g() { return 1; }\n", nowB: now, in: Linked, binds: true},
			{name: "hidden in the library", a: was, b: "int g() { return 1; }\n", nowB: strings.Replace(now, "struct Timer", hidden, 1), in: Linked},
			{name: "hidden in the program", a: strings.Replace(was, "struct Timer", hidden, 1), b: "int g() { return 1; }\n", nowB: now, in: Linked},
			{name: "protected", a: was, b: "int g() { return 1; }\n", nowB: strings.Replace(now, "struct Timer", shut, 1), in: Linked, noSymbol: true},
			{name: "another namespace", a: was, b: "int g() { return 1; }\n", nowB: "namespace other { " + timer("2") + "}\nusing namespace other;\n" + calls, in: Linked},
			{name: "no namespace", a: was, b: "int g() { return 1; }\n", nowB: "namespace { " + timer("2") + "}\n" + calls, in: Linked},
			{name: "a copied header", a: header("one", "1"), b: "int g() { return 1; }\n", nowB: header("two", "2"), in: Linked},
		} {
			t.Run(e.name, func(t *testing.T) {
				if e.noSymbol && runtime.GOOS == "darwin" {
					t.Skip("Mach-O has no protected names")
				}
				file := func(src, name string) *obj.File {
					f := compileWith(t, cxx, src)
					var err error
					if f.Places, _, err = layout.Places(f.Path); err != nil {
						t.Fatal(err)
					}
					for n, at := range f.Places {
						if filepath.Base(at.File) == "a.cpp" {
							at.File = name
							f.Places[n] = at
						}
					}
					return f
				}
				var parts []Part
				names := []string{"/x/a.c", cmp.Or(e.of, "/x/b.c")}
				for i, text := range []string{e.a, e.b} {
					p := apart(runtime.GOOS, "a.c", file(text, names[i]), uint64(i)<<24)
					p.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
					p.First, p.Scope, p.Loaded, p.Exports, p.Odd = runtime.GOOS != "darwin", []Scope{Main, e.in}[i], uint64(i), i == 0 && e.exports, i == 1 && e.odd
					p.Name = []string{"", "libb.so"}[i]
					p.Binds = func() bool { return i == 1 && e.binds }
					p.Bound = func(_ string, own uint64) (uint64, error) { return own, nil }
					parts = append(parts, Part{Program: p})
					if now := []string{e.nowA, e.nowB}[i]; now != "" {
						parts[i].Changes = []Change{{Source: "a.c", New: file(now, names[i])}}
					}
				}
				_, err := Link(parts)
				if e.why == "" && err != nil || e.why != "" && (err == nil || !strings.Contains(err.Error(), e.why+"libb.so. Give one")) {
					t.Errorf("%v, want %q", err, e.why)
				}
			})
		}
	})
}

func TestDistinct(t *testing.T) {
	for _, e := range []struct {
		a, b string
		want bool
	}{
		{"/x/a.cpp", "/x/b.cpp", true}, {"/x/a/u.h", "/x/b/u.h", true}, {"/x/u.h", "/x/./y/../u.h", false},
		{"../inc/u.h", "/x/inc/u.h", false}, {"../u.h", "inc/u.h", false}, {"", "/x/a.cpp", false}, {"/x/bu.h", "u.h", true},
	} {
		if distinct(e.a, e.b) != e.want || distinct(e.b, e.a) != e.want {
			t.Errorf("%s and %s: %v", e.a, e.b, !e.want)
		}
	}
}
