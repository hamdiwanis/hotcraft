package link

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const generators = `#include <coroutine>
struct Gen {
	struct promise_type {
		int v = 0;
		Gen get_return_object() { return {std::coroutine_handle<promise_type>::from_promise(*this)}; }
		std::suspend_always initial_suspend() noexcept { return {}; }
		std::suspend_always final_suspend() noexcept { return {}; }
		std::suspend_always yield_value(int x) { v = x; return {}; }
		void return_void() {}
		void unhandled_exception() {}
	};
	std::coroutine_handle<promise_type> h;
	~Gen() { h.destroy(); }
	int next() { h.resume(); return h.promise().v; }
};
int calls;
__attribute__((noinline)) int shown(int x) { return x + calls++; }
static Gen count(int from) { for (int i = 0;; i++) { co_yield shown(from + i); co_yield i; } }
__attribute__((noinline)) Gen all(int from) { Gen in = count(from); for (;;) co_yield in.next() * 10; }
__attribute__((noinline)) Gen other(int from) { for (;;) co_yield from * 3; }
int sum() { Gen a = all(1), b = other(2); return a.next() + b.next(); }
`

func TestCoroutines(t *testing.T) {
	eachCompiler(t, func(t *testing.T, cxx string) {
		clang, count, all := isClang(t, cxx), prefix()+"_ZL5counti", prefix()+"_Z3alli"
		for _, level := range []string{"-O0", "-O2"} {
			open := obj.Open
			if level == "-O2" {
				open = obj.OpenOptimised
			}
			read := func(src string) *obj.File {
				t.Helper()
				out, err := compiled("a.cpp", src, cxx, "-std=c++20", "-g", level, "-ffunction-sections", "-fdata-sections", "-fPIC")
				if err != nil {
					t.Fatal(err)
				}
				f, err := open(out)
				if err != nil {
					t.Fatal(err)
				}
				if _, f.Lambdas, err = layout.Read(out, os.ReadFile); err != nil {
					t.Fatal(err)
				}
				return f
			}
			start := func() *Program {
				p := started("linux", map[string]*obj.File{"a.c": read(generators)})
				p.Optimised = map[string]bool{"a.c": level == "-O2"}
				p.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
				return p
			}
			// where lists the addresses of what goes on with a coroutine.
			where := func(p *Program) map[uint64]string {
				out := map[uint64]string{}
				for n, k := range p.Locals["a.c"] {
					if of, _ := obj.Coroutine(n); of != "" && k.Kind == obj.Text {
						out[k.Addr] = n
					}
				}
				return out
			}
			along := []string{count}
			if level == "-O2" { // the one around it begins it
				along = []string{all, count}
			}
			p, src, old := start(), generators, map[uint64]string{}
			for _, e := range []struct {
				name, from, to string
				begun          []string
			}{
				{"a body", "co_yield i;", "co_yield -i;", along},
				{"again", "co_yield -i;", "co_yield i * 5;", along},
				{"a variable more", "for (int i = 0;; i++) {", "for (long i = 0, j = from;; i++, j--) { co_yield j;", along},
				{"only the one around it", "in.next() * 10", "in.next() * 20", []string{all}},
				{"another function", "x + calls++", "x - calls++", nil},
				{"back", "for (long i = 0, j = from;; i++, j--) { co_yield j;", "for (int i = 0;; i++) {", along},
			} {
				if src = strings.Replace(src, e.from, e.to, 1); e.name == "another function" && level == "-O2" {
					refused(t, p, "a coroutine that began in the old code of "+count+" may still wait", Change{Source: "a.c", New: read(src)})
					src = strings.Replace(src, e.to, e.from, 1)
					continue
				}
				was := where(p)
				maps.Copy(old, was)
				l := p.live(t, Change{Source: "a.c", New: read(src)})
				l.Spend()
				if slices.Sort(l.Begun); !slices.Equal(l.Begun, e.begun) || len(l.Added) > 0 {
					t.Errorf("%s: new ones of %q, want %q, and added %q", e.name, l.Begun, e.begun, l.Added)
				}
				for _, r := range l.Redirects {
					if n := old[r.At]; n != "" {
						t.Errorf("%s: %s is redirected", e.name, n)
					}
				}
				for at, n := range where(p) {
					of, _ := obj.Coroutine(n)
					if moved := was[at] == ""; moved != slices.Contains(e.begun, obj.Begins(of)) {
						t.Errorf("%s: %s moved: %v", e.name, n, moved)
					}
				}
				for _, n := range e.begun {
					if p.Globals[n] != nil && !slices.Contains(l.Names(), n) {
						t.Errorf("%s: %s is not redirected", e.name, n)
					}
				}
			}
			p = start()
			p.live(t, Change{Source: "a.c", New: read(strings.Replace(generators, "co_yield i;", "co_yield -i;", 1))})
			for _, o := range p.old {
				if o.begun && len(o.spans) > 0 {
					t.Errorf("%s has to leave", o.name)
				}
			}
			p.Left(nil)
			if level == "-O2" && !slices.ContainsFunc(p.old, func(o retired) bool { return o.begun }) {
				t.Error("the old code is forgotten")
			}
			carried := Change{Source: "a.c", New: read(strings.Replace(generators, "co_yield i;", "co_yield -i;", 1)), Carry: true}
			refused(t, p, "a layout changed, and a coroutine that waits may still use the old one: "+count, carried)
			refused(t, start(), "a coroutine changed, and one that waits would go on in the new code", carried)

			head, _, _ := strings.Cut(generators, "int calls;")
			if level == "-O2" {
				p := started("linux", map[string]*obj.File{"a.c": read(head + "Gen one() { co_yield 1; }\n")})
				p.Optimised, p.Lookup = map[string]bool{"a.c": true}, func(string) (uint64, error) { return 9 << 20, nil }
				p.live(t, Change{Source: "a.c", New: read(head + "Gen one() { co_yield 2; }\n")})
				none := Change{Source: "a.c", New: read(head + "Gen one() { return {nullptr}; }\n"), Relies: never}
				p.live(t, none)
				if _, err := Deoptimize([]Part{{p, []Change{none}}}); err == nil || !strings.Contains(err.Error(), "_Z3onev is a coroutine") {
					t.Errorf("without optimisation: %v", err)
				}
			}

			p = start()
			for n := range p.Locals["a.c"] {
				if of, _ := obj.Coroutine(n); of != "" && strings.HasSuffix(obj.Begins(of), "_ZL5counti") {
					delete(p.Locals["a.c"], n)
				}
			}
			another := strings.NewReplacer("co_yield i;", "co_yield -i;", "int sum()", "Gen added(int from) { Gen in = count(from); co_yield in.next(); }\nint sum()").Replace(generators)
			if l := p.live(t, Change{Source: "a.c", New: read(another)}); slices.Contains(l.Begun, count) || slices.Contains(l.Begun, prefix()+"_Z5addedi") {
				t.Errorf("the program didn't have all of %q", l.Begun)
			}

			if level == "-O0" {
				const moves = "__attribute__((noinline)) Gen other(int from) { for (;;) co_yield from * 3; }\n"
				p = started("linux", map[string]*obj.File{"a.c": read(generators), "b.c": read(head)})
				p.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
				left := Change{Source: "a.c", New: read(strings.Replace(generators, moves, "Gen other(int from);\n", 1))}
				refused(t, p, "a coroutine changed, and one that waits would go on in the new code", left, Change{Source: "b.c", New: read(head + strings.Replace(moves, "from * 3", "from * 4", 1))})
				if l := p.live(t, left, Change{Source: "b.c", New: read(head + moves)}); len(l.Begun) > 0 {
					t.Errorf("moved to another file: new ones of %q", l.Begun)
				}

				// Only one of the two can throw, so clang only needs unhandled_exception there.
				const calm = "int any(int);\nstatic int step(int x) { return x + 1; }\nGen one() { for (int n = 0;;) { n = step(n); co_yield n; } }\n"
				p = started("linux", map[string]*obj.File{"a.c": read(head + calm)})
				p.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
				for _, from := range []string{"any(n)", "step(n)", "any(n + 1)", "step(n)"} {
					p.live(t, Change{Source: "a.c", New: read(head + strings.Replace(calm, "step(n)", from, 1))})
				}
			}

			once := strings.Replace(generators, "int sum()", "static Gen only(int from) { for (;;) co_yield from * 7; }\nstatic Gen first = only(1);\nint sum()", 1)
			p = started("linux", map[string]*obj.File{"a.c": read(once)})
			p.Optimised, p.Lookup = map[string]bool{"a.c": level == "-O2"}, func(string) (uint64, error) { return 9 << 20, nil }
			refused(t, p, "_ZL4onlyi changed, and it only runs at startup", Change{Source: "a.c", New: read(strings.Replace(once, "from * 7", "from * 8", 1))})

			// The same code for constants elsewhere.
			table := "extern const int table[]; const int table[] = {1, 2, 3};\n"
			p = started("linux", map[string]*obj.File{"a.c": read(table), "b.c": read("extern const int table[];\n" + strings.Replace(generators, "from * 3", "table[from]", 1))})
			p.Optimised, p.Lookup = map[string]bool{"a.c": level == "-O2", "b.c": level == "-O2"}, func(string) (uint64, error) { return 9 << 20, nil }
			if c := (Change{Source: "a.c", New: read(strings.Replace(table, "3}", "4}", 1))}); clang && level == "-O2" {
				refused(t, p, "_Z5otheri is a coroutine, and its optimised code doesn't show what a suspended one keeps", c)
			} else if l := p.live(t, c); len(l.Begun) > 0 || len(l.Names()) == 0 {
				t.Errorf("a constant elsewhere: new ones of %q, and patched %q", l.Begun, l.Names())
			}
		}
		if !clang {
			fitted := strings.Replace(generators, "static Gen count", "#pragma GCC optimize(\"O2\")\nstatic Gen count", 1)
			read := func(src string) *obj.File { return compileWith(t, cxx, src) }
			p := started("linux", map[string]*obj.File{"a.c": read(fitted)})
			p.Lookup = func(string) (uint64, error) { return 9 << 20, nil }
			refused(t, p, "a coroutine changed, and one that waits would go on in the new code", Change{Source: "a.c", New: read(strings.Replace(fitted, "co_yield i;", "co_yield -i;", 1))})
		}
	})
}
