package link

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func compileWith(t *testing.T, cxx, src string) *obj.File {
	t.Helper()
	out, err := compiled("a.cpp", src, append(strings.Fields(cxx), "-std=c++20", "-g", "-O0", "-ffunction-sections", "-fdata-sections")...)
	if err != nil {
		t.Fatal(err)
	}
	f, err := obj.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, f.Lambdas, err = layout.Read(out, os.ReadFile); err != nil {
		t.Fatal(err)
	}
	return f
}

// eachCompiler runs a test with each compiler that is there.
func eachCompiler(t *testing.T, test func(t *testing.T, cxx string)) {
	for _, cxx := range []string{"g++", "clang++"} {
		if _, err := exec.LookPath(cxx); err != nil {
			continue
		}
		t.Run(cxx, func(t *testing.T) {
			t.Parallel()
			test(t, cxx)
		})
	}
}

func isClang(t *testing.T, cxx string) bool {
	t.Helper()
	b, err := exec.Command(cxx, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(b), "clang")
}

// programOf makes a program that has all of the files.
func programOf(files map[string]*obj.File) *Program {
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{}, Objects: map[string]*obj.File{}}
	for src, f := range files {
		p.Locals[src] = map[string]*Known{}
		p.add(src, f)
		p.Baseline(src, f)
	}
	return p
}

func (p *Program) add(src string, f *obj.File) {
	for n, s := range f.Defs {
		if t := p.table(src, s.Global); s.Atom != nil && t[n] == nil {
			t[n] = &Known{Addr: 1, Size: 100, FP: f.Fingerprint(s.Atom)}
		}
	}
}

func (p *Program) Match(changes []Change) []string { return Match([]Part{{p, changes}}) }

// save does what Link does with the names, the second time it is tried. The
// files are the program's then.
func (p *Program) save(files map[string]*obj.File) []string {
	var changes []Change
	for _, src := range []string{"a", "b"} {
		if f := files[src]; f != nil {
			changes = append(changes, Change{Source: src, New: f})
		}
	}
	first := p.Match(changes)
	if why := p.Match(changes); !slices.Equal(why, first) {
		return append(why, "but first: "+strings.Join(first, "; "))
	} else if why != nil {
		return why
	}
	for _, c := range changes {
		files[c.Source] = c.New
		p.add(c.Source, c.New)
		p.Objects[c.Source] = c.New
		if c.matched != nil {
			c.matched()
		}
	}
	return nil
}

// marks finds the lambdas by the numbers from 7000 to 7999 in their code and in
// their static variables.
func marks(f *obj.File) map[int]string {
	out := map[int]string{}
	arm := func(b []byte, i int) int { // a move, or an addition or subtraction in two parts
		w := le.Uint32(b[i:])
		if w>>23&0xff == 0xa5 && w>>21&3 == 0 {
			return int(w >> 5 & 0xffff)
		}
		if w>>22&0x7f != 0x45 || i+8 > len(b) || le.Uint32(b[i+4:])>>22&0x7f != 0x44 {
			return 0
		}
		return int(w>>10&0xfff<<12 | le.Uint32(b[i+4:])>>10&0xfff)
	}
	all, _ := f.Unnamed()
	for _, u := range all {
		if len(u.Bodies) == 0 {
			continue
		}
		data := slices.DeleteFunc(slices.Clone(u.Symbols), func(s *obj.Sym) bool { return s.Atom.Kind != obj.Data })
		for _, b := range append(data, u.Bodies...) {
			for i := 0; i+4 <= len(b.Atom.Data); i++ {
				n := int(le.Uint32(b.Atom.Data[i:]))
				if runtime.GOARCH == "arm64" && b.Atom.Kind == obj.Text && i%4 == 0 {
					n = arm(b.Atom.Data, i)
				}
				if n >= 7000 && n < 8000 {
					out[n] = u.ID
				}
			}
		}
	}
	return out
}

// check saves versions of a file one after the other. Lambdas are the same one
// if the last two digits of their marks are. A version that starts with "refused:"
// and a part of the reason must not go in.
func check(t *testing.T, cxx, head string, versions []string) {
	t.Helper()
	var p *Program
	is := map[int]string{}
	for i, v := range versions {
		why, refused := "", strings.HasPrefix(v, "refused:")
		if refused {
			why, v, _ = strings.Cut(strings.TrimPrefix(v, "refused:"), "\n")
		}
		files := map[string]*obj.File{"a": compileWith(t, cxx, head+v)}
		if p == nil {
			p = programOf(files)
		} else if got := strings.Join(p.save(files), "; "); refused != (got != "") || !strings.Contains(got, why) {
			t.Fatalf("version %d: %q, want %q\n%s", i, got, why, v)
		} else if refused {
			continue
		}
		same(t, is, files["a"], v, nil)
	}
}

// same checks that lambdas are what they were, but for those that took the
// place of another.
func same(t *testing.T, is map[int]string, f *obj.File, src string, replaces func(is, was int) bool) {
	t.Helper()
	of := map[string]int{}
	for n, id := range is {
		of[id] = n
	}
	for mark, id := range marks(f) {
		n := mark % 100
		if was, ok := is[n]; ok && was != id {
			t.Fatalf("%d is now %s, and was %s\n%s", mark, id, was, src)
		}
		if other, ok := of[id]; ok && other != n {
			if replaces == nil || !replaces(n, other) {
				t.Fatalf("%d is now %s, and that was %d\n%s", mark, id, other, src)
			}
			delete(is, other)
		}
		is[n], of[id] = id, n
	}
}

const erased = `
struct Call { virtual int call(int) = 0; };
template <class F> struct Holds : Call { F f; Holds(F f) : f(f) {} int call(int x) override { return f(x); } };
struct Fn { Call *c; template <class F> Fn(F f) : c(new Holds<F>(f)) {} };
void use(Fn);
`

func TestLambdas(t *testing.T) {
	in := func(body string) string {
		return "void f(int a, long b) {\n" + body + "\n}\nvoid g() { use([](int x) { return x - 7090; }); }\n"
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		for name, versions := range map[string][]string{
			"add before, add after, remove, move, bring back": {
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
				in("use([a](int x) { return x - a - 7003; });\nuse([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
				in("use([a](int x) { return x - a - 7003; });\nuse([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });\nuse([b](int x) { return b + x + 7004; });"),
				in("use([a](int x) { return x - a - 7003; });\nuse([a](int x) { return x * a - 7002; });\nuse([b](int x) { return b + x + 7004; });"),
				in("use([b](int x) { return b + x + 7004; });\nuse([a](int x) { return x * a - 7002; });\nuse([a](int x) { return x - a - 7003; });"),
				in("use([a](int x) { return x + a + 7001; });\nuse([b](int x) { return b + x + 7004; });\nuse([a](int x) { return x * a - 7002; });\nuse([a](int x) { return x - a - 7003; });"),
			},
			"change": {
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });\nuse([a](int x) { return x - a - 7003; });"),
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7102; });\nuse([a](int x) { return x - a - 7003; });"),
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a * a - 7202 / x; });\nuse([a](int x) { return x - a - 7003; });\nuse([b](int x) { return b + x + 7004; });"),
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x - a - 7003; });\nuse([b](int x) { return b + x + 7104; });"),
				in("use([a](int x) { return x + a + 7005; });\nuse([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x - a - 7103; });\nuse([b](int x) { return b + x + 7104; });"),
			},
			"not clear": {
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
				"refused:the captures of a lambda changed: " + prefix() + "_Z1fil\n" + in("use([a, b](int x) { return x + a + 7101; });\nuse([a](int x) { return x * a - 7002; });"),
				"refused:the captures of a lambda changed: " + prefix() + "_Z1fil\n" + in("use([&a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
				"refused:the parameters of a lambda changed: " + prefix() + "_Z1fil\n" + in("use([a](long x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
				"refused:can't tell them apart\n" + in("use([a](int x) { return x - a - 7101; });\nuse([a](int x) { return x - a + 7102; });"),
				"refused:can't tell them apart\n" + in("use([a](int x) { return x * a - 7102; });\nuse([a](int x) { return x + a + 7101; });"),
				"refused:can't tell them apart\n" + in("use([a](int x) { return x + a + 7101; });\nuse([a](int x) { return x - a - 7003; });\nuse([a](int x) { return x * a - 7002; });"),
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
			},
			"values that change places": {
				"enum { A = 7001, B = 7002 };\n" + in("use([a](int x) { return x + a + A; });\nuse([a](int x) { return x + a + B; });"),
				"refused:can't tell them apart\nenum { A = 7002, B = 7001 };\n" + in("use([a](int x) { return x + a + A; });\nuse([a](int x) { return x + a + B; });"),
				"enum { A = 7001, B = 7002 };\n" + in("use([a](int x) { return x + a + B; });\nuse([a](int x) { return x + a + A; });"),
			},
			"values of lambdas in one line": {
				"enum { A = 7001, B = 7002 };\n" + in("use([a](int x) { return x + a + A; }); use([a](int x) { return x + a + B; });"),
				"refused:can't tell them apart\nenum { A = 7002, B = 7001 };\n" + in("use([a](int x) { return x + a + A; }); use([a](int x) { return x + a + B; });"),
			},
			"just alike": {
				in("use([a](int x) { return x + a; });\nuse([a](int x) { return x * a - 7002; });"),
				in("use([a](int x) { return x + a; });\nuse([a](int x) { return x * a - 7002; });\nuse([a](int x) { return x + a; });"),
				in("use([a](int x) { return x + a; });\nuse([a](int x) { return x * a - 7102; });\nuse([a](int x) { return x + a; });"),
				"refused:just like it\n" + in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7102; });\nuse([a](int x) { return x + a; });"),
			},
			"just alike with statics": {
				in("use([a](int x) { static int n; return x + a + n++; });"),
				"refused:static variables\n" + in("use([a](int x) { static int n; return x + a + n++; });\nuse([a](int x) { static int n; return x + a + n++; });"),
			},
			"statics with other values that change places": {
				in("auto one = [a](int x) { static int n = 7001; return x + a + n++; };\nauto two = [a](int x) { static int n = 7002; return x + a + n++; };\nuse(one); use(two);"),
				in("auto two = [a](int x) { static int n = 7002; return x + a + n++; };\nauto one = [a](int x) { static int n = 7001; return x + a + n++; };\nuse(one); use(two);"),
				in("a++;\nauto one = [a](int x) { static int n = 7001; return x + a + n++; };\nauto two = [a](int x) { static int n = 7002; return x + a + n++; };\nuse(one); use(two);"),
				"refused:can't tell them apart\n" + in("auto one = [a](int x) { static int n = 7002; return x + a + n++; };\nauto two = [a](int x) { static int n = 7001; return x + a + n++; };\nuse(one); use(two);"),
				in("auto one = [a](int x) { static int n = 7001; return x + a + n++; };\nauto two = [a](int x) { static int n = 7102; return x + a + n++; };\nuse(one); use(two);"),
				in("a++;"),
				in("auto two = [a](int x) { static int n = 7102; return x + a + n++; };\nauto one = [a](int x) { static int n = 7001; return x + a + n++; };\nuse(one); use(two);"),
			},
			"nested": {
				in("use([a](int x) { use([x](int y) { return y + x + 7001; }); return x + a + 7002; });"),
				in("use([a](int x) { return x * a * 7003; });\nuse([a](int x) { use([x](int y) { return y + x + 7001; }); return x + a + 7002; });"),
				in("use([a](int x) { return x * a * 7003; });\nuse([a](int x) { use([x](int y) { return y - x + 7004; }); use([x](int y) { return y + x + 7001; }); return x + a + 7002; });"),
				in("use([a](int x) { return x * a * 7003; });\nuse([a](int x) { use([x](int y) { return y - x + 7004; }); use([x](int y) { return y + x + 7101; }); return x + a + 7002; });"),
			},
			"another function": {
				in("use([a](int x) { return x + a + 7001; });\nuse([a](int x) { return x * a - 7002; });"),
				in("use([a](int x) { return x * a - 7002; });") + "void h(int a) { use([a](int x) { return x + a + 7003; }); }",
				in("") + "void h(int a) { use([a](int x) { return x + a + 7003; }); }",
				in("use([a](int x) { return x * a - 7004; });") + "void h(int a) { use([a](int x) { return x + a + 7003; }); }",
			},
			"globals, members, templates": {
				"Fn g1 = [](int x) { return x + 7001; };\ninline Fn g2 = [](int x) { return x + 7002; };\nstruct M { Fn a = [](int x) { return x + 7003; }; Fn b = [](int x) { return x + 7004; }; };\nM m;\ntemplate <class T> void tf(T a) { use([a](int x) { return x + a + 7005; }); }\nvoid f() { tf(1); }",
				"static Fn g0 = [](int x) { return x - 7010; };\nFn g1 = [](int x) { return x + 7001; };\ninline Fn g2 = [](int x) { return x + 7002; };\nstruct M { Fn a = [](int x) { return x + 7003; }; Fn b = [](int x) { return x + 7004; }; };\nM m;\ntemplate <class T> void tf(T a) { use([a](int x) { return x - a - 7006; }); use([a](int x) { return x + a + 7005; }); }\nvoid f() { tf(1); use([](int x) { return x * 7007; }); }",
			},
			"generic": {
				in("auto g1 = [a](auto x) { return x + a + 7001; };\nauto g2 = [a](auto x) { return x * a - 7002; };\ng1(1); g2(1); g2(1L);"),
				in("auto g3 = [a](auto x) { return x - a - 7003; };\nauto g1 = [a](auto x) { return x + a + 7001; };\nauto g2 = [a](auto x) { return x * a - 7002; };\ng1(1); g2(1); g2(1L); g3(1);"),
				in("auto g3 = [a](auto x) { return x - a - 7103; };\nauto g1 = [a](auto x) { return x + a + 7001; };\nauto g2 = [a](auto x) { return x * a - 7002; };\ng1(1); g2(1); g2(1L); g3(1);"),
				"refused:captures\n" + in("auto g3 = [b](auto x) { return x - b - 7103; };\nauto g1 = [a](auto x) { return x + a + 7001; };\nauto g2 = [a](auto x) { return x * a - 7002; };\ng1(1); g2(1); g2(1L); g3(1);"),
			},
			"unnamed structs": {
				"template <class T> int t(T) { return T::n + 7000; }\n" + in("struct { enum { n = 1 }; } s1; t(s1);\nuse([a](int x) { return x + a + 7002; });"),
				"template <class T> int t(T) { return T::n + 7000; }\n" + in("struct { enum { n = 3 }; } s3; t(s3);\nstruct { enum { n = 1 }; } s1; t(s1);\nuse([a](int x) { return x * a + 7004; });\nuse([a](int x) { return x + a + 7002; });"),
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				check(t, cxx, erased, versions)
			})
		}
	})
}

// A new layout changes the code of lambdas that nobody edited, even to that of
// another.
func TestLambdasNewLayout(t *testing.T) {
	const u, v = "\tuse([p](int x) { return x + p->u; });\n", "\tuse([p](int x) { return x + p->v; });\n"
	src := func(fields, lambdas, more string) string {
		return "#include <functional>\nvoid use(std::function<int(int)>);\nstruct P { int " + fields + "; };\nvoid f(P *p) {\n" + lambdas + "}\n" + more
	}
	const g = "void g(P *p) { use([p](int x) { return x * p->u; }); }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		build := func(more string) *Program {
			return programOf(map[string]*obj.File{"a": compileWith(t, cxx, src("u, v", u+v, more))})
		}
		for _, c := range []struct{ name, before, src, why string }{
			{"fields change places", "", src("v, u", u+v, ""), ""},
			{"a field before them", "", src("n, u, v", u+v, ""), ""},
			{"a new function", "", src("v, u", u+v, g), ""},
			{"lambdas change places too", "", src("v, u", v+u, ""), "can't tell"},
			{"one goes", "", src("v, u", u, ""), "can't tell the lambdas apart: " + prefix() + "_Z1fP1P"},
			{"one comes", "", src("v, u", u+v+v, ""), "can't tell the lambdas apart: " + prefix() + "_Z1fP1P"},
			{"one is gone", src("u, v", u, ""), src("v, u", u, ""), "a lambda that was removed may still use the old one: " + prefix() + "_Z1fP1P"},
		} {
			p := build("")
			if c.before != "" {
				if why := p.save(map[string]*obj.File{"a": compileWith(t, cxx, c.before)}); why != nil {
					t.Fatal(why)
				}
			}
			changes := []Change{{Source: "a", New: compileWith(t, cxx, c.src), Carry: true}}
			why := strings.Join(p.Match(changes), "; ")
			if f := changes[0].New; c.why == "" && (why != "" || f != f.Compiled()) || !strings.Contains(why, c.why) {
				t.Errorf("%s: %q, want %q", c.name, why, c.why)
			}
		}
		p := build(g)
		if why := p.Match([]Change{{Source: "a", New: compileWith(t, cxx, src("v, u", u+v, "")), Carry: true}}); len(why) != 1 || !strings.Contains(why[0], "removed may still use the old one: "+prefix()+"_Z1gP1P") {
			t.Errorf("a function goes: %q", why)
		}
		p, f := build(""), compileWith(t, cxx, src("v, u", u+v, ""))
		for n, l := range f.Lambdas {
			l.Text = ""
			f.Lambdas[n] = l
		}
		if why := p.Match([]Change{{Source: "a", New: f, Carry: true}}); len(why) != 1 {
			t.Errorf("without the source: %q", why)
		}
	})
}

// After a restart, the program is as it was built, and the last save goes in
// again.
func TestLambdasAfterRestart(t *testing.T) {
	src := func(lambdas ...int) string {
		s := "template <class F> int run(F f) { return f(1); }\nint f(int a) {\n\tint n = 0;\n"
		for _, l := range lambdas {
			s += fmt.Sprintf("\tn += run([a](int x) { return a * x + %d; });\n", l)
		}
		return s + "\treturn n;\n}\n"
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		built, last := compileWith(t, cxx, src(7001, 7002)), compileWith(t, cxx, src(7004, 7001, 7002))
		first := marks(built)
		p := programOf(map[string]*obj.File{"a": built})
		for _, f := range []*obj.File{compileWith(t, cxx, src(7001)), last} {
			if why := p.save(map[string]*obj.File{"a": f}); why != nil {
				t.Fatal(why)
			}
		}
		changes := []Change{{Source: "a", New: last}}
		if why := p.Match(changes); why != nil || changes[0].New == last || changes[0].New != p.Objects["a"] {
			t.Errorf("no change, but %q", why)
		}
		p = programOf(map[string]*obj.File{"a": built})
		if why := p.save(map[string]*obj.File{"a": last}); why != nil {
			t.Fatal(why)
		}
		now := marks(p.Objects["a"])
		if now[7001] != first[7001] || now[7002] != first[7002] || now[7004] == "" {
			t.Errorf("built with %v, now %v", first, now)
		}
	})
}

// Several files have the lambdas of an inline function. They get the same
// numbers in all.
func TestSharedLambdas(t *testing.T) {
	v1 := "inline void f(int a) { use([a](int x) { return x + a + 7001; }); }\n"
	v2 := "inline void f(int a) { use([a](int x) { return x * a + 7002; }); use([a](int x) { return x + a + 7001; }); }\n"
	v3 := "inline void f(int a) { use([a](int x) { return x * a + 7002; }); use([a](int x) { return x + a + 7101; }); }\n"
	call := "void %s() { f(1); }"
	other := "void %s() { use([](int x) { return x + 7090; }); }"
	eachCompiler(t, func(t *testing.T, cxx string) {
		one := func(head, body, name string) *obj.File {
			return compileWith(t, cxx, erased+head+fmt.Sprintf(body, name))
		}
		p := programOf(map[string]*obj.File{"a": one(v1, call, "a"), "b": one(v1, other, "b")})
		is := map[string]map[int]string{"a": {}, "b": {}}
		for i, files := range []map[string]*obj.File{
			{"a": one(v2, call, "a"), "b": one(v2, call, "b")},
			{"a": one(v2, other, "a")},
			{"a": one(v2, call, "a")},
			{"a": one(v2, other, "a"), "b": one(v2, other, "b")},
			{"a": one(v2, other, "a"), "b": one(v2, call, "b")},
			{"a": one(v2, call, "a")},
			{"b": one(v2, other, "b")},
			{"a": one(v2, call, "a"), "b": one(v2, call, "b")},
			{"a": one(v3, call, "a"), "b": one(v3, call, "b")},
		} {
			if why := p.save(files); why != nil {
				t.Fatalf("save %d: %s", i, why)
			}
			for src, f := range files {
				same(t, is[src], f, fmt.Sprintf("save %d of %s", i, src), nil)
			}
			for m, id := range is["a"] {
				if b, ok := is["b"][m]; ok && b != id && m != 90 {
					t.Errorf("save %d: %d is %s in one file and %s in the other", i, m, id, b)
				}
			}
		}
	})
}

// A program and its library have the same file, and other lambdas from before.
// Each keeps its own numbers for them.
func TestLambdasInModules(t *testing.T) {
	const a, b, c = "\tuse([a](int x) { return x + a + 7001; });\n", "\tuse([a](int x) { return x * a - 7002; });\n", "\tuse([a](int x) { return (x ^ a) + 7003; });\n"
	src := func(kind string, lambdas ...string) string {
		return erased + kind + " void f(int a) {\n" + strings.Join(lambdas, "") + "}\nvoid g() { f(1); }\n"
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		for _, kind := range []string{"", "static", "inline"} {
			exe := programOf(map[string]*obj.File{"a": compileWith(t, cxx, src(kind, a))})
			newer := compileWith(t, cxx, src(kind, b, a))
			if why := exe.save(map[string]*obj.File{"a": newer}); why != nil {
				t.Fatal(why)
			}
			lib := programOf(map[string]*obj.File{"a": newer}) // built and loaded after that save
			was := map[*Program]map[int]string{exe: marks(exe.Objects["a"]), lib: marks(lib.Objects["a"])}
			if maps.Equal(was[exe], was[lib]) {
				t.Fatalf("%s: the same numbers: %v", kind, was[lib])
			}
			f := compileWith(t, cxx, src(kind, b, a, c))
			parts := []Part{{exe, []Change{{Source: "a", New: f}}}, {lib, []Change{{Source: "a", New: f}}}}
			why := strings.Join(Match(parts), "; ")
			if kind == "inline" { // the loader may take the function of either
				if !strings.Contains(why, "a lambda changed in different ways in the files that have it") {
					t.Errorf("%s: %q", kind, why)
				}
				continue
			}
			if why != "" {
				t.Errorf("%s: %s", kind, why)
			}
			for _, p := range parts {
				is := marks(p.Changes[0].New)
				if is[7001] != was[p.Program][7001] || is[7002] != was[p.Program][7002] || is[7003] == "" {
					t.Errorf("%s: %v, and before %v", kind, is, was[p.Program])
				}
			}
		}
	})
}

// A new lambda of an inline function doesn't get the number that one in another
// module has.
func TestNewLambdaInModules(t *testing.T) {
	const a, b, c = "\tuse([a](int x) { return x + a + 7001; });\n", "\tuse([a](int x) { return x * a - 7002; });\n", "\tuse([a](int x) { return (x ^ a) + 7003; });\n"
	src := func(lambdas ...string) string {
		return erased + "inline void f(int a) {\n" + strings.Join(lambdas, "") + "}\nvoid g() { f(1); }\n"
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		exe, lib := programOf(map[string]*obj.File{"a": compileWith(t, cxx, src(a))}), programOf(map[string]*obj.File{"b": compileWith(t, cxx, src(a, b))})
		parts := []Part{{exe, []Change{{Source: "a", New: compileWith(t, cxx, src(a, c))}}}, {lib, nil}}
		if why := Match(parts); why != nil {
			t.Fatal(why)
		}
		if is, other := marks(parts[0].Changes[0].New)[7003], marks(lib.Objects["b"])[7002]; is == "" || is == other {
			t.Errorf("the new lambda is %q, and another one %s", is, other)
		}
	})
}

// The program starts to use an inline function that its library has. Later saves
// change both.
func TestLambdaOfOtherModule(t *testing.T) {
	const a, b, c = "\tuse([a](int x) { return x + a + shared + 7001; });\n", "\tuse([a](int x) { return x * a - 7002; });\n", "\tuse([a](int x) { return (x ^ a) + 7003; });\n"
	const none = "void g() {}\n"
	src := func(lambdas ...string) string {
		return erased + "extern int shared;\ninline void f(int a) {\n" + strings.Join(lambdas, "") + "}\nvoid g() { f(1); }\n"
	}
	eachCompiler(t, func(t *testing.T, cxx string) {
		file := func(option, src string) *obj.File { return compileWith(t, cxx+" "+option, src) }
		both := func(exe, lib *Program, src string) (map[int]string, map[int]string) {
			t.Helper()
			parts := []Part{{exe, []Change{{Source: "a", New: file("-fPIE", src)}}}, {lib, []Change{{Source: "b", New: file("-fPIC", src)}}}}
			if why := Match(parts); why != nil {
				t.Fatal(why)
			}
			return marks(parts[0].Changes[0].New), marks(parts[1].Changes[0].New)
		}
		for _, first := range [][]string{{b, a}, {a}} {
			exe, lib := programOf(map[string]*obj.File{"a": file("-fPIE", none)}), programOf(map[string]*obj.File{"b": file("-fPIC", src(first...))})
			if why := lib.save(map[string]*obj.File{"b": file("-fPIC", src(a))}); why != nil {
				t.Fatal(why)
			}
			parts := []Part{{exe, []Change{{Source: "a", New: file("-fPIE", src(a))}}}, {lib, nil}}
			if why := Match(parts); why != nil {
				t.Fatal(why)
			}
			is, has := marks(parts[0].Changes[0].New), marks(lib.Objects["b"])
			if is[7001] == "" || is[7001] != has[7001] {
				t.Errorf("%q in the program, %q in the library", is, has)
			}
			exe.add("a", parts[0].Changes[0].New)
			exe.Objects["a"] = parts[0].Changes[0].New
			parts[0].Changes[0].matched()
			x, y := both(exe, lib, src(a, c))
			if x[7001] != is[7001] || !maps.Equal(x, y) || len(x) != 2 {
				t.Errorf("%q in the program, %q in the library", x, y)
			}
		}

		// Another lambda, or one whose number the program had for another before.
		lib := programOf(map[string]*obj.File{"b": file("-fPIC", src(a))})
		had := programOf(map[string]*obj.File{"a": file("-fPIE", src(b))})
		if why := had.save(map[string]*obj.File{"a": file("-fPIE", none)}); why != nil {
			t.Fatal(why)
		}
		for exe, l := range map[*Program]string{programOf(map[string]*obj.File{"a": file("-fPIE", none)}): c, had: a} {
			parts := []Part{{exe, []Change{{Source: "a", New: file("-fPIE", src(l))}}}, {lib, nil}}
			if why := Match(parts); why != nil {
				t.Fatal(why)
			}
			if is, has := marks(parts[0].Changes[0].New), marks(lib.Objects["b"])[7001]; len(is) != 1 || is[7001] == has || is[7003] == has {
				t.Errorf("%q in the program, but %s is taken", is, has)
			}
		}
	})
}

// Random edits: whatever goes in, a closure keeps its lambda. An edit of one
// kind must go in.
func TestRandomLambdas(t *testing.T) {
	eachCompiler(t, func(t *testing.T, cxx string) {
		for seed := range uint64(4) {
			t.Run(fmt.Sprint(seed), func(t *testing.T) {
				t.Parallel()
				randomLambdas(t, cxx, rand.New(rand.NewPCG(seed, 2)), 10)
			})
		}
	})
}

type lambda struct {
	id, version  int
	captures, op string
	shift        int
	static       bool
}

func (l lambda) String() string {
	s := ""
	if l.static {
		s = "static int n = 1; "
	}
	x := strings.Repeat(l.op+" (x | 1) ", l.shift)
	return fmt.Sprintf("\nuse([%s](int x) { %sreturn x %s%s a + %d; });", l.captures, s, x, l.op, 7000+100*l.version+l.id)
}

func randomLambdas(t *testing.T, cxx string, r *rand.Rand, saves int) {
	last := 0
	fresh := func() lambda {
		last++
		return lambda{id: last, captures: []string{"a", "&a", "a, b"}[r.IntN(3)], op: []string{"+", "*", "-", "^"}[r.IntN(4)], shift: r.IntN(4), static: r.IntN(4) == 0}
	}
	var fns [2][]lambda
	for i := range fns {
		for range 3 + r.IntN(4) {
			fns[i] = append(fns[i], fresh())
		}
	}
	source := func() string {
		var b strings.Builder
		b.WriteString(erased)
		for i, f := range fns {
			fmt.Fprintf(&b, "%s void f%d(int a, long b) {\n", []string{"", "inline"}[i], i)
			for _, l := range f {
				fmt.Fprintln(&b, l)
			}
			b.WriteString("}\n")
		}
		return b.String() + "void g() { f0(1, 2); f1(1, 2); }\n"
	}
	edits := []func(f *[]lambda){
		func(f *[]lambda) { *f = slices.Insert(*f, r.IntN(len(*f)+1), fresh()) },
		func(f *[]lambda) {
			if len(*f) > 1 {
				i := r.IntN(len(*f))
				*f = slices.Delete(*f, i, i+1)
			}
		},
		func(f *[]lambda) { r.Shuffle(len(*f), func(i, j int) { (*f)[i], (*f)[j] = (*f)[j], (*f)[i] }) },
		func(f *[]lambda) {
			l := &(*f)[r.IntN(len(*f))]
			l.version = (l.version + 1) % 10
			l.shift = r.IntN(4)
		},
	}
	f := compileWith(t, cxx, source())
	p, is := programOf(map[string]*obj.File{"a": f}), map[int]string{}
	same(t, is, f, source(), nil)
	in := 0
	for range saves {
		before := [2][]lambda{slices.Clone(fns[0]), slices.Clone(fns[1])}
		n := 1 + r.IntN(3)
		kind := r.IntN(len(edits))
		mixed := n > 1 && kind == 3 // several changes in one function
		for range n {
			edits[kind](&fns[r.IntN(2)])
			if r.IntN(2) == 0 {
				kind, mixed = r.IntN(len(edits)), true
			}
		}
		if why := p.save(map[string]*obj.File{"a": compileWith(t, cxx, source())}); why != nil {
			if !mixed {
				t.Fatalf("edit %d refused: %s\n%v\n%v", kind, why, before, fns)
			}
			fns = before
			continue
		}
		in++
		same(t, is, p.Objects["a"], fmt.Sprint("before:\n", before[0], "\n", before[1], "\nafter:\n", fns[0], "\n", fns[1]), func(is, was int) bool {
			find := func(fns [2][]lambda, id int) *lambda {
				for _, l := range slices.Concat(fns[0], fns[1]) {
					if l.id == id {
						return &l
					}
				}
				return nil
			}
			n, o := find(fns, is), find(before, was)
			return o != nil && find(fns, was) == nil && find(before, is) == nil && o.captures == n.captures
		})
	}
	t.Logf("%d of %d saves went in", in, saves)
}
