package link

import (
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestNested(t *testing.T) {
	const (
		always = "static inline __attribute__((always_inline)) "
		early  = "int early(int n) { int k = n; int f(int x) { return x - k; } return f(1); }\n"
		one    = "int g(int n) { int k = n; int f(int x) { return x + k; } return f(1); }\n"
		two    = "int g(int n) { int k = n, m = 2; int f(int x) { return x + k; } int by(int x) { return f(x) * k; } return by(1) + m; }\n"
		inner  = "int g(int n) { int k = n; int f(int x) { int in(int y) { return y + k; } return in(x) + 1; } return f(1); }\n"
	)
	names := func(rs []Redirect) (out []string) {
		for _, r := range rs {
			n, _, _ := strings.Cut(r.Name, ".") // compilers number them in different ways
			out = append(out, n)
		}
		slices.Sort(out)
		return out
	}
	for _, cc := range compilers()["linux"] {
		cc = append(slices.Clone(cc), "-fno-stack-protector")
		none := func(src string) *obj.File {
			out, err := compiled("a.c", src, append(slices.Clone(cc), "-g0", "-ffunction-sections", "-fPIC")...)
			if err != nil {
				t.Fatal(err)
			}
			f, err := obj.Open(out)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		if _, err := compiled("a.c", one, cc...); err != nil {
			continue // only gcc has them
		}
		for _, c := range []struct{ name, old, from, to, own, redirected string }{
			{"only the inner one", two, "x + k", "x - k", "", "f"},
			{"the frame too", two, "x + k", "x + k + m", "by f", "g"},
			{"only the outer one", two, "+ m", "- m", "by f", "g"},
			{"the innermost", inner, "y + k", "y - k", "", "in"},
			{"the middle one", inner, "+ 1;", "+ 2;", "in", "f"},
			{"the outermost", inner, "return f(1)", "return f(2)", "f in", "g"},
			{"another number", one, "int g(", early + "int g(", "f", "g"},
			{"always inlined", always + one + "int h(int n) { return g(n); }\n", "x + k", "x - k", "f", "h"},
		} {
			p := started("linux", map[string]*obj.File{"a.c": object(t, cc, c.old)})
			l := p.live(t, Change{Source: "a.c", New: object(t, cc, strings.Replace(c.old, c.from, c.to, 1))})
			if own, to := strings.Join(names(l.Nested), " "), strings.Join(names(l.Redirects), " "); own != c.own || to != c.redirected {
				t.Errorf("%s: own code for %q, want %q, and redirected %q, want %q", c.name, own, c.own, to, c.redirected)
			}
		}
		p := started("linux", map[string]*obj.File{"a.c": none(one)})
		if l := p.live(t, Change{Source: "a.c", New: none(strings.Replace(one, "x + k", "x - k", 1))}); len(l.Nested) != 1 {
			t.Errorf("without debug information: own code for %q", names(l.Nested))
		}
	}
}
