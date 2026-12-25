package link

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestTwins(t *testing.T) {
	const timer = "struct Timer { int left = 0; int stop() { return 1; } };\n"
	const one, two, three = timer + "int f() { return Timer().stop(); }\n", "struct Timer { int stop() { return 2; } };\nint g() { return Timer().stop(); }\n", timer + "int g() { return Timer().stop(); }\n"
	const refused = "a.cpp each have a function _ZN5Timer4stopEv, and the program has only one of them. Give one of them another name"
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
