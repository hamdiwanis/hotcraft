package layout

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func compilers(t *testing.T, test func(t *testing.T, read func(src string) (Types, Lambdas, *obj.File)), options ...string) {
	for _, cxx := range []string{"g++", "clang++"} {
		if _, err := exec.LookPath(cxx); err != nil {
			continue
		}
		t.Run(cxx, func(t *testing.T) {
			dir := t.TempDir()
			test(t, func(src string) (Types, Lambdas, *obj.File) {
				t.Helper()
				in, out := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o")
				if err := os.WriteFile(in, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
				if b, err := exec.Command(cxx, append([]string{"-std=c++20", "-g", "-O0", "-ffunction-sections", "-c", in, "-o", out}, options...)...).CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, b)
				}
				types, lambdas, err := Read(out, os.ReadFile)
				if err != nil {
					t.Fatal(err)
				}
				f, err := obj.Open(out)
				if err != nil {
					t.Fatal(err)
				}
				return types, lambdas, f
			})
		})
	}
}

// An optimised file has the code of some lambdas only inside of others.
func TestInlinedLambdas(t *testing.T) {
	const src = `struct Call { virtual int call(int) = 0; } *kept[2];
template <class F> struct Holds : Call { F f; Holds(F f) : f(f) {} int call(int x) override { return f(x); } };
template <class F> void hold(int i, F f) { kept[i] = new Holds<F>(f); }
void f(int a, long b, char c) {
	hold(0, [a](int x) { return x + a; });
	hold(1, [b](int x) { return x * b; });
}`
	compilers(t, func(t *testing.T, read func(src string) (Types, Lambdas, *obj.File)) {
		captures := func(src string) (types Types, all []string) {
			types, lambdas, _ := read(src)
			for n, l := range lambdas {
				all = append(all, n+": "+l.Captures)
			}
			slices.Sort(all)
			return types, all
		}
		types, all := captures(src)
		for _, change := range [][2]string{{"[a]", "[a, c]"}, {"[b](int x) { return x * b", "[=](int x) { return x * b + c"}} {
			now, some := captures(strings.Replace(src, change[0], change[1], 1))
			if len(Changed(types, now)) == 0 && slices.Equal(all, some) {
				t.Errorf("%s: no change in %v, nor in %v", change[1], now, some)
			}
		}
		_, lambdas, f := read(src)
		f.Lambdas = lambdas
		var bodies []string
		for _, l := range f.LambdasByID() {
			bodies = append(bodies, l.Head+l.Body)
		}
		slices.Sort(bodies)
		const head = "void f ( int a , long b , char c ) { hold ("
		if want := []string{head + " 0 ,[ a ] ( int x ) { return x + a ; }", head + " 1 ,[ b ] ( int x ) { return x * b ; }"}; !slices.Equal(bodies, want) {
			t.Errorf("the lambdas are %q", bodies)
		}
		same, some := captures(strings.Replace(src, "x + a", "x - a", 1))
		if c := Changed(types, same); len(c) > 0 || !slices.Equal(all, some) {
			t.Errorf("other code: %v, %v", c, some)
		}
	}, "-O2")
}

// What is left of these bodies is only a static variable of each.
func TestLambdasWithStatics(t *testing.T) {
	const src = `extern int now;
template <class F> static inline void each(F f) { for (int i = 0; i < now; i++) f(i); }
void f() {
	each([](int x) { static long n; now += n += x; });
	each([](int x) { static long n = 5; now += [](int y) { static long m; return m += y; }(x) + n++; });
}`
	compilers(t, func(t *testing.T, read func(src string) (Types, Lambdas, *obj.File)) {
		_, lambdas, f := read(src)
		f.Lambdas = lambdas
		by := f.LambdasByID()
		found := 0
		for symbol, y := range f.Defs {
			want := ""
			switch name := strings.TrimLeft(symbol, "_"); {
			case !strings.HasPrefix(name, "ZZ"):
				continue
			case strings.HasSuffix(name, "1m"):
				want = "( int y ) { static long m ;"
			case y.Atom.Kind == obj.Data:
				want = "( int x ) { static long n = 5 ;"
			default:
				want = "( int x ) { static long n ;"
			}
			found++
			for id := range f.About(symbol) {
				if l := by[id]; !strings.Contains(l.Body, want) || strings.Contains(l.Body[len(want):], "int x") {
					t.Errorf("%s is in %q", symbol, l.Body)
				}
			}
		}
		if found != 3 {
			t.Errorf("%d variables", found)
		}
	}, "-O2")
}

// Every lambda with code has its captures and its place, whatever it is in.
func TestLambdas(t *testing.T) {
	src := `int use(int);
template <class F> int run(F f) { return f(1); }
auto global = [](int x) { return x; };
inline auto shared = [](int x) { return x + 1; };
struct S { int m = run([this](int x) { return x + (this != nullptr); }); int f(); };
int S::f() { return run([this](int x) { return m + x; }) + run([*this](int x) mutable { return m += x; }); }
template <class T> T t(T a) { return run([a](int x) { return a + x; }); }
namespace { int hidden(int a) { return run([a](int x) { return a + x; }); } }
inline int in(int a) { return run([&a](int x) { return a += x; }); }
template <class T> struct C {
	T m = 0;
	template <bool A> int mixed(T &x) {
		auto a = [&](char c) { return m + c; };
		auto b = [&] { return m + x; };
		auto c = [this](T d) mutable { return m + d; };
		auto d = [this, &x]() { return m - x; };
		return a('a') + b() + c(x) + d();
	}
};
int main(int argc, char **argv) {
	auto generic = [argc](auto x) { return argc + x; };
	static auto still = [](int x) { static int n; return n += x; };
	auto constant = [](int x) constexpr noexcept { return x; };
	auto nested = [argc](int x) { return run([x, argc](int y) { return x + y + argc; }); };
	int (*plain)(int) = [](int x) { return x; };
	S s;
	C<int> c;
	return c.mixed<true>(argc) + generic(1) + generic(2L) + still(1) + constant(1) + nested(1) + plain(1) + s.f() + t(1) + t(1L) + hidden(1) + in(1) + global(1) + shared(1);
}
`
	compilers(t, func(t *testing.T, read func(string) (Types, Lambdas, *obj.File)) {
		_, lambdas, f := read(src)
		f.Lambdas = lambdas
		all, unread := f.Unnamed()
		if len(unread) > 0 {
			t.Errorf("can't read %v", unread)
		}
		lines := map[int64]int{}
		for _, u := range all {
			if len(u.Bodies) == 0 {
				continue
			}
			if lines[u.Line]++; u.Captures == "" || !strings.Contains(u.Text, "return") || filepath.Base(u.File) != "a.cpp" {
				t.Errorf("%s: %+v", u.Bodies[0].Name, u.Lambda)
			}
		}
		for i, l := range strings.Split(src, "\n") {
			want := strings.Count(l, "](") + strings.Count(l, "] {")
			if strings.HasPrefix(l, "template <class T> T t(") {
				want = 2
			}
			if lines[int64(i+1)] != want {
				t.Errorf("line %d has %d lambdas, want %d: %s", i+1, lines[int64(i+1)], want, l)
			}
		}
	})
}

// A std::function has functions for its lambda. Its captures aren't reported
// as the layout of something in the library.
func TestStdFunction(t *testing.T) {
	src := func(captures string) string {
		return "#include <functional>\nstd::function<int(int)> f(int a, long b) { return [" + captures + "](int x) { return x + a; }; }\n"
	}
	compilers(t, func(t *testing.T, read func(string) (Types, Lambdas, *obj.File)) {
		old, a, _ := read(src("a"))
		other, b, _ := read(src("a, b"))
		for _, n := range Changed(old, other) {
			if !strings.HasPrefix(n, "function ") {
				t.Errorf("%q", n)
			}
		}
		for s, l := range a {
			if strings.HasPrefix(s, "_ZZ1f") && l.Captures == b[s].Captures {
				t.Errorf("%s: %s", s, l.Captures)
			}
		}
	})
}

// A coroutine's frame is its own, and its functions aren't other forms of the one
// that begins it.
func TestCoroutines(t *testing.T) {
	src := func(body string) string {
		return `#include <coroutine>
struct Gen { struct promise_type {
	int v = 0;
	Gen get_return_object() { return {std::coroutine_handle<promise_type>::from_promise(*this)}; }
	std::suspend_always initial_suspend() noexcept { return {}; }
	std::suspend_always final_suspend() noexcept { return {}; }
	std::suspend_always yield_value(int x) { v = x; return {}; }
	void return_void() {}
	void unhandled_exception() {}
}; std::coroutine_handle<promise_type> h; };
int use(const void *);
struct S { int k; Gen member(int from) { for (;;) { ` + body + ` co_yield from + k; } } };
static Gen plain(int from) { ` + body + ` co_yield from; co_yield use(&from); }
Gen all(int from) { auto f = [](int from) -> Gen { ` + body + ` co_yield from; }; S s{3}; s.member(from); f(from); Gen g = plain(from); g.h.resume(); return g; }
`
	}
	for _, level := range []string{"-O0", "-O2"} {
		compilers(t, func(t *testing.T, read func(string) (Types, Lambdas, *obj.File)) {
			old, _, _ := read(src(""))
			if strings.Contains(old["function _ZN1S6memberEi"], "\n") {
				t.Errorf("%q", old["function _ZN1S6memberEi"])
			}
			for _, body := range []string{"long q[4]; use(q); co_yield 7; use(q);", "struct D { ~D() { use(this); } } d;", "co_return;"} {
				new, _, _ := read(src(body))
				for _, n := range append(Changed(old, new), Changed(new, old)...) {
					t.Errorf("%s: %s: %q, %q", body, n, old[n], new[n])
				}
			}
		}, "-std=c++20", level)
	}
}

// In C, a struct often only has the name of a typedef.
func TestTypedef(t *testing.T) {
	src := func(member string) string {
		return "typedef struct { int a; " + member + " } Point;\ntypedef Point Alias;\nint f(Point *p) { Point q = *p; return q.a; }\n"
	}
	compilers(t, func(t *testing.T, read func(string) (Types, Lambdas, *obj.File)) {
		old, _, _ := read(src(""))
		same, _, _ := read("\n" + src(""))
		more, _, _ := read(src("int b;"))
		if d := Changed(old, same); len(d) > 0 {
			t.Errorf("nothing changed, but %q", d)
		}
		if d := Changed(old, more); !slices.Contains(d, "Point") {
			t.Errorf("a new member: %q", d)
		}
	})
}

// Templates over unnamed types have names with a place in them, and several
// can have the same name.
func TestUnnamedTypes(t *testing.T) {
	src := func(before, captures, member, passed string) string {
		return `template <class T> struct Box { T t; int get() { return t(1); } };
template <class T> Box<T> box(T t) { return {t}; }
template <class T> struct Hold { T t; };
template <class T> int hold(T t) { static Hold<T> h; h.t = t; return h.t.a; }
template <class T> int pass(T t) { return t.a; }
` + before + `int f(int a, long b) {
	struct { int a; ` + member + ` } s = {a};
	struct { int a; ` + passed + ` } p = {a};
	return box([` + captures + `](int x) { return a + x; }).get() + hold(s) + pass(p);
}
`
	}
	compilers(t, func(t *testing.T, read func(string) (Types, Lambdas, *obj.File)) {
		types := func(src string) Types { ts, _, _ := read(src); return ts }
		old := types(src("", "a", "", ""))
		for _, c := range []struct {
			name, src string
			changed   bool
		}{
			{"moved lines", src("\n\n\n", "a", "", ""), false},
			{"another lambda", src("int g(int a) { return box([a](int x) { return a * x; }).get(); }\n", "a", "", ""), false},
			{"another struct", src("int g(int a) { struct { int a; long b; } q = {a}; return pass(q); }\n", "a", "", ""), false},
			{"other captures", src("", "a, b", "", ""), true},
			{"another member", src("", "a", "long b;", ""), true},
			{"another member of an argument", src("", "a", "", "long b;"), true},
		} {
			if d := Changed(old, types(c.src)); len(d) > 0 != c.changed {
				t.Errorf("%s: %q", c.name, d)
			}
		}
	})
}

func prefix() string {
	if runtime.GOOS == "darwin" {
		return "_"
	}
	return ""
}

// The source is found wherever the build was started.
func TestBuildElsewhere(t *testing.T) {
	src := t.TempDir()
	in, out := filepath.Join(src, "a.cpp"), filepath.Join(src, "a.o")
	if err := os.WriteFile(in, []byte("int f(int a) { return [a](int x) { return x + a; }(1); }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cxx := range []string{"g++", "clang++"} {
		for _, dir := range []string{src, "/usr", "/"} {
			c := exec.Command(cxx, "-g", "-c", in, "-o", out)
			c.Dir = dir
			if b, err := c.CombinedOutput(); err != nil {
				t.Logf("%s: %v\n%s", cxx, err, b)
				continue
			}
			_, lambdas, err := Read(out, os.ReadFile)
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range lambdas {
				if l.File != in || !strings.Contains(l.Text, "x + a") {
					t.Errorf("%s in %s: %+v", cxx, dir, l)
				}
			}
			if len(lambdas) != 1 {
				t.Errorf("%s in %s: %v", cxx, dir, lambdas)
			}
			places, _, err := Places(out)
			if p := places[prefix()+"_Z1fi"]; err != nil || p.File != in {
				t.Errorf("%s in %s: f is in %s, %v", cxx, dir, p.File, err)
			}
		}
	}
}
