package link

import (
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// valued makes a program in which each function and variable has an address.
func valued(files map[string]*obj.File) *Program {
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{}, Fresh: map[string]bool{}, Optimised: map[string]bool{},
		Page: 4096, Code: 1 << 20, CodeEnd: 2 << 20, DataAt: 2 << 20, DataEnd: 3 << 20, JumpSize: hostJump()}
	p.Lookup = func(name string) (uint64, error) {
		if n := strings.TrimLeft(name, "_"); !strings.HasPrefix(n, "Z") && n != name || strings.HasPrefix(n, "ZN1VD") {
			return 9 << 20, nil
		}
		return 0, nil
	}
	p.Globals["__dso_handle"] = &Known{Addr: 64}
	addr := uint64(4096)
	for src, f := range files {
		for _, a := range f.Atoms {
			for _, n := range a.Names {
				if t := p.table(src, n.Global); t[n.Name] == nil {
					t[n.Name] = &Known{Addr: addr + n.Off, Size: a.Size, TLS: a.Kind == obj.TLS}
				}
			}
			addr += (a.Size + 127) &^ 63
		}
	}
	for src, f := range files {
		p.Baseline(src, f)
	}
	return p
}

// variable finds one by what follows the last "::" or "ZGV" and that.
func (p *Program) variable(source, name string) *Known {
	guard := strings.HasPrefix(name, "guard ")
	name = strings.TrimPrefix(name, "guard ")
	f := p.Objects[source]
	if f == nil {
		return nil
	}
	for _, a := range f.Atoms {
		if a.Kind == obj.Text || a.Kind == obj.ROData || a.Name() == "" || isGuard(a.Name()) != guard {
			continue
		}
		if s := path(a.Name()); strings.TrimLeft(s[strings.LastIndex(s, "::")+2:], "0123456789") == name {
			return p.find(source, a)
		}
	}
	return nil
}

const (
	callsTwo = "long fa(); long fb();\nlong f() { return fa() + fb(); }\n"
	counter  = "long hits(int by) { static long n = 100; n += by; return n; }\nlong show() { return hits(1); }\n"
	classV   = "struct V { long n; V(long n) : n(n) {} ~V(); };\n"
)

func TestValues(t *testing.T) {
	const refused = "its value would be lost"
	replaced := func(s string, pairs ...string) string { return strings.NewReplacer(pairs...).Replace(s) }
	in := func(files ...string) map[string]string {
		out := map[string]string{}
		for i := 0; i < len(files); i += 2 {
			out[files[i]] = files[i+1]
		}
		return out
	}
	one := func(text string) map[string]string { return in("a.cpp", text) }
	const n = "static long n = 100;\n"
	const uses, other = "long fa() { return ++n; }\n", "long fb() { return 1; }\n"
	const more = "hits(int by, int more)"
	for _, c := range []struct {
		name     string
		was, now map[string]string
		in       string // where the variable is after the save
		new      bool   // it is another one
		why      string
	}{
		{name: "to another file", was: in("a.cpp", n+uses, "b.cpp", other), now: in("a.cpp", "extern long n;\n"+uses, "b.cpp", "long n = 100;\n"+other), in: "b.cpp"},
		{name: "not exported there", was: in("a.cpp", "long n = 100;\n"+uses, "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", n+"long fb() { return ++n; }\n"), in: "b.cpp"},
		{name: "static in both", was: in("a.cpp", n+uses, "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", n+"long fb() { return ++n; }\n"), in: "b.cpp"},
		{name: "both files have one", was: in("a.cpp", n+uses, "b.cpp", n+"long fb() { return ++n; }\n"), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", n+"long fb() { return n += 2; }\n"), in: "b.cpp", new: true},
		{name: "the old file keeps it", was: in("a.cpp", n+uses, "b.cpp", other), now: in("a.cpp", n+replaced(uses, "++n", "n += 2"), "b.cpp", n+"long fb() { return ++n; }\n"), in: "b.cpp", new: true},
		{name: "two new ones", was: in("a.cpp", n+uses, "b.cpp", other, "c.cpp", "long fc() { return 1; }\n"), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", n+"long fb() { return ++n; }\n", "c.cpp", n+"long fc() { return ++n; }\n"), why: refused},
		{name: "two old ones", was: in("a.cpp", n+uses, "b.cpp", other, "c.cpp", n+"long fc() { return ++n; }\n"), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", n+"long fb() { return ++n; }\n", "c.cpp", "long fc() { return 1; }\n"), why: refused},
		{name: "another size", was: in("a.cpp", n+uses, "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", "static short n = 100;\nlong fb() { return ++n; }\n"), why: "the size of"},
		{name: "in a static function", was: in("a.cpp", "static long next() { static long n = 100; return ++n; }\nlong fa() { return next(); }\n", "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", "static long next() { static long n = 100; return ++n; }\nlong fb() { return next(); }\n"), in: "b.cpp"},
		{name: "out of a namespace", was: in("a.cpp", "namespace app { long n = 100; }\nlong fa() { return ++app::n; }\n", "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", "long n = 100;\nlong fb() { return ++n; }\n"), why: refused},
		{name: "into one", was: in("a.cpp", "long n = 100;\n"+uses, "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", "namespace app { long n = 100; }\nlong fb() { return ++app::n; }\n"), why: refused},
		{name: "out of a class", was: in("a.cpp", "struct A { static long n; };\nlong A::n = 100;\nlong fa() { return ++A::n; }\n", "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", "long n = 100;\nlong fb() { return ++n; }\n"), why: refused},
		{name: "of a thread", was: in("a.cpp", "static thread_local long n = 100;\n"+uses, "b.cpp", other), now: in("a.cpp", "long fa() { return 1; }\n", "b.cpp", "static thread_local long n = 100;\nlong fb() { return ++n; }\n"), in: "b.cpp"},

		{name: "more parameters", was: one(counter), now: one(replaced(counter, "hits(int by)", more, "hits(1)", "hits(1, 0)")), in: "a.cpp"},
		{name: "a static function", was: one("static " + counter), now: one("static " + replaced(counter, "hits(int by)", more, "hits(1)", "hits(1, 0)")), in: "a.cpp"},
		{name: "in a namespace without a name", was: one("namespace {\n" + replaced(counter, "long show", "}\nlong show")), now: one("namespace {\n" + replaced(counter, "hits(int by)", more, "hits(1)", "hits(1, 0)", "long show", "}\nlong show")), in: "a.cpp"},
		{name: "into a namespace without a name", was: one(counter), now: one("namespace {\n" + replaced(counter, "long show", "}\nlong show")), in: "a.cpp"},
		{name: "noexcept", was: one(counter), now: one(replaced(counter, "by)", "by) noexcept")), in: "a.cpp"},
		{name: "a const member", was: one("struct C { long hits(); };\nlong C::hits() { static long n = 100; return ++n; }\n"), now: one("struct C { long hits() const; };\nlong C::hits() const { static long n = 100; return ++n; }\n"), in: "a.cpp"},
		{name: "a member in a header", was: in("a.cpp", "struct C { long hits() { static long n = 100; return ++n; } };\nlong fa() { return C().hits(); }\n", "b.cpp", "struct C { long hits() { static long n = 100; return ++n; } };\nlong fb() { return C().hits(); }\n"), now: in("a.cpp", "struct C { long hits(int by) { static long n = 100; return n += by; } };\nlong fa() { return C().hits(1); }\n", "b.cpp", "struct C { long hits(int by) { static long n = 100; return n += by; } };\nlong fb() { return C().hits(1); }\n"), in: "b.cpp"},
		{name: "a template", was: one("template<class T> long hits(T by) { static long n = 100; return n += by; }\nlong show() { return hits(1); }\n"), now: one("template<class T> long hits(T by, int more) { static long n = 100; return n += by; }\nlong show() { return hits(1, 0); }\n"), in: "a.cpp"},
		{name: "a template for another type", was: one("template<class T> long hits(T by) { static long n = 100; return n += by; }\nlong show() { return hits(1); }\n"), now: one("template<class T> long hits(T by) { static long n = 100; return n += by; }\nlong show() { return hits(1L); }\n"), in: "a.cpp", new: true},
		{name: "an object", was: one(classV + "long hits(int by) { static V n(100); return n.n += by; }\nlong show() { return hits(1); }\n"), now: one(classV + "long hits(int by, int) { static V n(100); return n.n += by; }\nlong show() { return hits(1, 0); }\n"), in: "a.cpp"},
		{name: "set up only now", was: one(counter), now: one("long show();\n" + replaced(counter, "hits(int by)", more, "hits(1)", "hits(1, 0)", "= 100", "= show()")), why: refused},
		{name: "in a thread", was: one(replaced(counter, "static", "static thread_local")), now: one(replaced(counter, "static", "static thread_local", "hits(int by)", more, "hits(1)", "hits(1, 0)")), in: "a.cpp"},
		{name: "in a lambda", was: one("long hits(int by) { return [&] { static long n = 100; return n += by; }(); }\nlong show() { return hits(1); }\n"), now: one("long hits(int by, int) { return [&] { static long n = 100; return n += by; }(); }\nlong show() { return hits(1, 0); }\n"), why: refused},
		{name: "into a namespace", was: one(counter), now: one("namespace ns {\n" + replaced(counter, "long show", "}\nlong show", "return hits", "return ns::hits")), why: refused},
		{name: "into a class", was: one(counter), now: one("struct C { static long hits(int by); };\nlong C::" + replaced(counter[5:], "return hits", "return C::hits")), why: refused},
		{name: "out of the function", was: one(counter), now: one("static " + replaced(counter, "static long n = 100;", "", "long hits", "long n = 100;\nlong hits")), why: refused},
		{name: "two functions of the name", was: one(counter + "long hits(long by) { static long n = 7; return n += by; }\n"), now: one(replaced(counter, "hits(int by)", more, "hits(1)", "hits(1, 0)") + "long hits(long by, long) { static long n = 7; return n += by; }\n"), why: refused},
		{name: "another one stays", was: one(counter + "long hits(long by) { static long m = 7; return m += by; }\n"), now: one(replaced(counter, "hits(int by)", more, "hits(1)", "hits(1, 0)") + "long hits(long by) { static long m = 7; return m += by; }\n"), in: "a.cpp"},
		{name: "one more function", was: one(counter), now: one(counter + "long hits(long by) { static long m = 7; return m += by; }\n"), in: "a.cpp"},
		{name: "two variables of the name", was: one(replaced(counter, "return n;", "{ static long n = 5; ++n; } return n;")), now: one(replaced(counter, "return n;", "{ static long n = 5; ++n; } return n;", "hits(int by)", more, "hits(1)", "hits(1, 0)")), why: refused},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachCompiler(t, func(t *testing.T, cxx string) {
				files := map[string]*obj.File{"main.cpp": compileWith(t, cxx, callsTwo)}
				for src, text := range c.was {
					files[src] = compileWith(t, cxx, text)
				}
				p := valued(files)
				had, guard := p.variable("a.cpp", "n"), p.variable("a.cpp", "guard n")
				var there, back []Change
				for src, text := range c.now {
					there = append(there, Change{Source: src, New: compileWith(t, cxx, text)})
					back = append(back, Change{Source: src, New: files[src]})
				}
				l, err := p.Link(there)
				if c.why != "" {
					if err == nil || !strings.Contains(err.Error(), c.why) {
						t.Fatalf("%v, want %q", err, c.why)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				l.Keep()
				l.Commit()
				if now := p.variable(c.in, "n"); now == nil || (now == had) == c.new {
					t.Errorf("n is %+v and was %+v", now, had)
				}
				if now := p.variable(c.in, "guard n"); now != guard {
					t.Errorf("its guard is %+v and was %+v", now, guard)
				}
				if len(l.Inits) > 0 {
					t.Error("it would be set up again")
				}
				if c.new {
					return
				}
				p.live(t, back...)
				if now := p.variable("a.cpp", "n"); now != had {
					t.Errorf("undone, n is %+v and was %+v", now, had)
				}
			})
		})
	}
}

// Code that comes back with its old text only runs again if all that it refers to
// is still what it was.
func TestComesBack(t *testing.T) {
	const n, fa = "static long n = 100;\n", "long fa() { return ++n; }\n"
	const table = "static long *const at[] = {&n};\nlong fa() { return ++*at[0]; }\n"
	const none, there = "long other() { return 1; }\n", n + "long fb() { return ++n; }\n"
	const one, two = "long hits(int by) { static long n = 100; return n += by; }\n", "long hits(int by, int) { static long n = 100; return n += by; }\n"
	const show = "long show() { return 1; }\n"
	for _, c := range []struct {
		name  string
		saves [][2]string // a.cpp and b.cpp
		again string      // the function that needs a new version at the end
	}{
		{"an overload", [][2]string{{one, show}, {two, show}, {one + two, show}}, "_Z4hitsi"},
		{"after another save", [][2]string{{one, show}, {two, show}, {two, show + none}, {one + two, show + none}}, "_Z4hitsi"},
		{"a variable of the file", [][2]string{{n + fa, show}, {none, there}, {n + fa, there}}, "_Z2fav"},
		{"through a constant", [][2]string{{n + table, show}, {none, there}, {n + table, there}}, "_Z2fav"},
		{"first the function", [][2]string{{n + fa, show}, {n + "long other() { return n; }\n", show}, {none, there}, {n + fa, there}}, "_Z2fav"},
		{"with a save between", [][2]string{{n + fa, show}, {none, there}, {none, there + "long more() { return 2; }\n"}, {n + fa, there}}, "_Z2fav"},
		{"undone", [][2]string{{n + fa, show}, {none, show}, {n + fa, show}}, ""},
		{"undone in both", [][2]string{{n + fa, show}, {none, there}, {n + fa, show}}, ""},
		{"undone parameters", [][2]string{{one, show}, {two, show}, {one, show}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			eachCompiler(t, func(t *testing.T, cxx string) {
				made := func(texts [2]string) (*obj.File, *obj.File) {
					return compileWith(t, cxx, texts[0]), compileWith(t, cxx, texts[1])
				}
				a, b := made(c.saves[0])
				p := valued(map[string]*obj.File{"a.cpp": a, "b.cpp": b, "main.cpp": compileWith(t, cxx, "int none() { return 1; }\n")})
				var names []string
				for i, s := range c.saves[1:] {
					a, b := made(s)
					patch, err := p.Link([]Change{{Source: "a.cpp", New: a}, {Source: "b.cpp", New: b}})
					if err != nil {
						t.Fatalf("save %d: %v", i+1, err)
					}
					patch.Keep()
					patch.Commit()
					names = nil
					for _, r := range patch.Redirects {
						names = append(names, strings.TrimPrefix(r.Name, prefix()))
					}
				}
				if got := slices.Contains(names, c.again); got != (c.again != "") || c.again == "" && len(names) > 0 {
					t.Errorf("%q got a new version, want %q", names, c.again)
				}
				again, err := p.Link([]Change{{Source: "a.cpp", New: a}})
				if last := c.saves[len(c.saves)-1]; last[0] == c.saves[0][0] && (err != nil || len(again.Redirects) > 0) {
					t.Errorf("saved again: %v, %+v", err, again)
				}
			})
		})
	}
}
