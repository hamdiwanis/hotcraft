package link

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// A new global can hold a closure before the save that brought it is live. If
// that fails, the next save has to find the same lambda again.
func TestNewGlobalWithLambda(t *testing.T) {
	const holder = "struct Holder { template <class F> Holder(F f) : call([](int x) { return F(*(F *)nullptr)(x); }) { (void)f; } int (*call)(int); };\n"
	const before = holder + "int f(int x) { return x; }\n"
	const global = "static Holder held([](int x) { return x + 7001; });\n"
	const after = holder + global + "int f(int x) { return held.call(x); }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := linked(compileWith(t, cxx, before))
		save := func(src string) *Patch {
			t.Helper()
			changes := []Change{{Source: "a.cpp", New: compileWith(t, cxx, src)}}
			if why := p.Match(changes); why != nil {
				t.Fatal(why)
			}
			patch, err := p.Link(changes)
			if err != nil {
				t.Fatal(err)
			}
			patch.Spend()
			return patch
		}
		first := save(after)
		if len(first.Inits) != 1 {
			t.Fatalf("%d functions set up the global", len(first.Inits))
		}
		first.Keep()
		again := save(after)
		if len(again.Inits) != 0 {
			t.Error("the global is set up twice")
		}
		again.Keep()
		again.Commit()
		if len(p.gone["a.cpp"]) != 0 {
			t.Errorf("%d lambdas are still taken for removed ones", len(p.gone["a.cpp"]))
		}
	})
}

// A removed global lives on. If it comes back, it is the same one, and changes
// to the lambdas that it uses reach it.
func TestGlobalWithLambdaComesBack(t *testing.T) {
	const holder = "struct Holder { template <class F> Holder(F f) : call([](int x) { return F(*(F *)nullptr)(x); }) { (void)f; } int (*call)(int); };\n"
	const before = holder + "int f(int x) { return x; }\n"
	const after = holder + "static Holder held([](int x) { return x + 7001; });\nint f(int x) { return held.call(x); }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := linked(compileWith(t, cxx, before))
		var bodies []string
		for _, src := range []string{after, before, after} {
			changes := []Change{{Source: "a.cpp", New: compileWith(t, cxx, src)}}
			if why := p.Match(changes); why != nil {
				t.Fatal(why)
			}
			patch, err := p.Link(changes)
			if err != nil {
				t.Fatal(err)
			}
			patch.Spend()
			patch.Keep()
			patch.Commit()
			all, _ := changes[0].New.Unnamed()
			bodies = append(bodies, strings.Join(slices.Sorted(maps.Keys(all)), " "))
		}
		if bodies[0] == "" || bodies[2] != bodies[0] {
			t.Errorf("the lambdas were %s and came back as %s", bodies[0], bodies[2])
		}
	})
}

// Compilers number static variables of one name in one function. A new one in a
// lambda would get the value of another.
func TestStaticsInLambdas(t *testing.T) {
	source := func(before, more string) string {
		return "template <class F> int use(F f) { return f(); }\nint f() {\nint r = 0;\n" + before +
			"r += use([] { int s = 7001; " + more + " { static int n = 1; s += n++; } { static int n = 10; s += n++; } return s; });\nreturn r;\n}\n"
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := linked(compileWith(t, cxx, source("", "")))
		save := func(src string) (*Patch, error) {
			changes := []Change{{Source: "a.cpp", New: compileWith(t, cxx, src)}}
			if why := p.Match(changes); why != nil {
				t.Fatal(why)
			}
			return p.Link(changes)
		}
		const lambda = "r += use([] { static int n = 5; return ++n + 7002; });\n"
		if _, err := save(source("", "{ static int n = 100; s += n++; }")); err == nil || !strings.Contains(err.Error(), "several static variables") {
			t.Errorf("one more in a lambda: %v", err)
		}
		patch, err := save(source(lambda, ""))
		if err != nil {
			t.Fatal(err)
		}
		if len(patch.Kept) > 0 || len(patch.Data) == 0 {
			t.Errorf("a lambda in front with one of its own: kept %q", patch.Kept)
		}
		patch.Spend()
		patch.Keep()
		patch.Commit()
		if _, err := save(source(lambda, "{ static int n = 100; s += n++; }")); err == nil || !strings.Contains(err.Error(), "several static variables") {
			t.Errorf("one more after that: %v", err)
		}
	})
}
