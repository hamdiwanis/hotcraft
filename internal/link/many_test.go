package link

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// From 65,280 sections on, symbols have the number of theirs elsewhere.
func TestManySections(t *testing.T) {
	t.Parallel()
	var many strings.Builder
	many.WriteString(`__asm__("`)
	for i := range 65300 {
		fmt.Fprintf(&many, `.section .f%d\n`, i)
	}
	many.WriteString(`.text\n");` + "\n")
	const text = "struct S { int a, b; } s = {1, 2}; static int calls;\nint f(int n) { static int own = 3; calls++; return s.a + own + n; }\nint g(void) { return f(1); }"
	for _, cc := range compilers()["linux"] {
		was, is := object(t, cc, many.String()+text), object(t, cc, many.String()+strings.Replace(text, "+ n;", "- n;", 1))
		p := started("linux", map[string]*obj.File{"a.c": was})
		if patch, err := p.Link([]Change{{Source: "a.c", New: is}}); err != nil || !slices.Equal(patch.Names(), []string{"f"}) {
			t.Errorf("%s: %v %v", cc, patch, err)
		}
		if lines, err := is.Lines(); err != nil || lines[is.Defs["f"].Atom.Addr].N != 3 {
			t.Errorf("%s: %v %v", cc, lines, err)
		}
		places, _, err := layout.Places(is.Path)
		if err != nil || places["f"].Line != 3 || places["g"].Line != 4 {
			t.Errorf("%s: %v %v", cc, places, err)
		}
		if f, err := obj.OpenOptimised(is.Path); err != nil || f.Vars["f.own"] == "" && f.Vars["f::own"] == "" {
			t.Errorf("%s: %v %v", cc, f, err)
		}
		if g, err := layout.Globals(is.Path); err != nil || g["s"] == (layout.Global{}) {
			t.Errorf("%s: %v %v", cc, g, err)
		}
		types := func(f *obj.File) layout.Types {
			ts, _, err := layout.Read(f.Path, os.ReadFile)
			if err != nil {
				t.Fatal(err)
			}
			return ts
		}
		other := object(t, cc, many.String()+strings.Replace(text, "int a, b", "int b, a", 1))
		if c := layout.Changed(types(was), types(other)); !slices.Contains(c, "S") {
			t.Errorf("%s: %q changed", cc, c)
		}
	}
}
