package link

import (
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestHeld(t *testing.T) {
	t.Parallel()
	const (
		callback = "int hit(int *h); int callback(int *h) { return hit(h); }\n"
		called   = "int called(void) { return 1; }\n"
		again    = "int again(void) { return 2; }\nint (*table)(void) = again;\n"
		virtual  = "int virtual(void) { return 3; }\nint (*const _ZTV1X[1])(void) = {virtual};\n"
		starts   = "int (*p)(int *);\nvoid start(void) { p = callback; called(); }\n"
		quiet    = "int (*p)(int *);\nvoid start(void) { p = 0; }\n"
		hit      = "int hit(int *h) { return h[1]; }\n"
	)
	for goos, cc := range compilers() {
		c := func(src string) *obj.File { return object(t, cc[0], src) }
		p := started(goos, map[string]*obj.File{"a.c": c(callback + called + again + virtual + starts), "b.c": c(hit)})
		held := func(want string, changes ...Change) {
			t.Helper()
			var got []string
			for _, g := range p.Held(changes) {
				got = append(got, strings.TrimLeft(g.Name, "_")+" "+g.Source)
			}
			if s := strings.Join(got, ", "); s != want {
				t.Errorf("%s: %q, want %q", goos, s, want)
			}
		}
		save := func(src string) {
			t.Helper()
			patch, err := p.Link([]Change{{Source: "a.c", New: c(src)}})
			if err != nil {
				t.Fatal(err)
			}
			patch.Commit()
		}
		none := Change{Source: "b.c", New: c("int other;")}

		held("")
		held("", none) // only called, by a function that is still there
		save(callback + called + again + virtual + quiet)
		save(virtual + quiet)
		held("again a.c, callback a.c")
		held("again a.c, callback a.c, hit b.c", none)
		save(callback + virtual + quiet)
		held("again a.c", none)

		x := c("int more(void) { return 3; }\nint (*const _ZTV1X[1])(void) = {more};\n" + callback + quiet)
		held("again a.c, virtual a.c", Change{Source: "a.c", New: x})
		for _, n := range []string{"_ZTV1X", "__ZTV1X"} {
			if d := x.Defs[n]; d != nil {
				held("again a.c", Change{Source: "a.c", New: x, Fresh: []*obj.Atom{d.Atom}})
			}
		}
	}
}
