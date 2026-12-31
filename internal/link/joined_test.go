package link

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// attempt links changes as a session does.
func (p *Program) attempt(changes ...Change) (*Patch, error) {
	parts := []Part{{p, changes}}
	if why := Match(parts); why != nil {
		return nil, &Restart{Reasons: why}
	}
	l, err := one(Link(parts))
	if err == nil {
		l.Spend()
	}
	return l, err
}

func (p *Program) goes(t *testing.T, changes ...Change) *Patch {
	t.Helper()
	l, err := p.attempt(changes...)
	if err != nil {
		t.Fatal(err)
	}
	l.Keep()
	l.Commit()
	return l
}

func (p *Program) fails(t *testing.T, why string, changes ...Change) {
	t.Helper()
	if _, err := p.attempt(changes...); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("%v, want %q", err, why)
	}
}

// ownNames makes a program whose libraries have none of these functions.
func ownNames(f *obj.File) *Program {
	p := linked(f)
	lookup := p.Lookup
	p.Lookup = func(name string) (uint64, error) {
		if strings.Contains(name, "fromNew") || strings.HasPrefix(strings.TrimPrefix(name, prefix()), "_Z1") {
			return 0, nil
		}
		return lookup(name)
	}
	return p
}

const value = "struct V { int n; V(int n) : n(n) {} ~V() { n = 0; } };\n"

func TestJoinedFile(t *testing.T) {
	const after = "int fromNew();\nint f() { return fromNew(); }\n"
	const added = value + "static V v(3);\nstatic auto twice = [](int x) { return x * 2 + 7001; };\nint fromNew() { return twice(v.n); }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := ownNames(compileWith(t, cxx, "int f() { return 1; }\n"))
		user := Change{Source: "a.cpp", New: compileWith(t, cxx, after)}
		l, err := p.attempt(user, Change{Source: "new.cpp", New: compileWith(t, cxx, added), Stray: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Inits) != 1 || !slices.Equal(l.Joined, []string{"new.cpp"}) || symbols(l.Fresh) != "ZL1v" {
			t.Errorf("%+v", l)
		}

		// The global is set up, but then the patch can't go live.
		l.Keep()
		l, err = p.attempt(user, Change{Source: "new.cpp", New: compileWith(t, cxx, strings.Replace(added, "return twice(v.n)", "return twice(v.n) + 1", 1)), Stray: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Inits) != 0 || !slices.Equal(l.Joined, []string{"new.cpp"}) || len(l.Redirects) != 2 {
			t.Errorf("the next save: %+v", l)
		}
		l.Keep()
		l.Commit()
		if p.Objects["new.cpp"] == nil || len(p.Spare)+len(p.loose)+len(p.gone["new.cpp"]) != 0 {
			t.Errorf("spare %v, loose %v, gone %v", p.Spare, p.loose, p.gone)
		}
	})
}

// A new file with thread-locals: its own, and one that only it defines.
func TestJoinedThreadLocals(t *testing.T) {
	p := ownNames(build(t, "int f() { return 1; }\n"))
	user := Change{Source: "a.cpp", New: build(t, "extern __thread int _Z1there;\nint f() { return _Z1there; }\n")}
	_, err := p.attempt(user)
	var re *Restart
	if !errors.As(err, &re) || symbols(re.Missing) != "Z1there" {
		t.Errorf("nothing says what is missing: %v", err)
	}
	l := p.goes(t, user, Change{Source: "new.cpp", New: build(t, "__thread int _Z1there = 5;\nstatic thread_local int own = 6;\nint g() { return own; }\n"), Stray: true})
	if len(l.ThreadLocals) != 1 || !slices.Equal(l.Joined, []string{"new.cpp"}) {
		t.Errorf("%+v", l)
	}
	l = p.goes(t, Change{Source: "a.cpp", New: build(t, "int g();\nextern __thread int _Z1there;\nint f() { return _Z1there + g(); }\n")})
	if len(l.ThreadLocals) != 1 {
		t.Errorf("the second one: %+v", l)
	}
}

// A file that was loaded, but didn't go live, is deleted.
func TestLooseFile(t *testing.T) {
	p := ownNames(build(t, "int f() { return 1; }\n"))
	user := Change{Source: "a.cpp", New: build(t, "int fromNew();\nint f() { return fromNew(); }\n")}
	added := Change{Source: "new.cpp", New: build(t, "int fromNew() { return 2; }\n"), Stray: true}
	l, err := p.attempt(user, added)
	if err != nil {
		t.Fatal(err)
	}
	l.Keep()
	p.fails(t, "the program has no "+prefix()+"_Z7fromNewv", user, Change{Source: "new.cpp"})
	added.Source = "other.cpp"
	if l = p.goes(t, user, Change{Source: "new.cpp"}, added); !slices.Equal(l.Joined, []string{"other.cpp"}) || symbols(l.Added) != "Z7fromNewv" {
		t.Errorf("%+v", l)
	}
}

func TestMovedGlobals(t *testing.T) {
	const v, w, more = "static V v(3);\nint f() { return ++v.n; }\n", "static V w(4);\nint h() { return ++w.n; }\n", "static V more(5);\nint g() { return more.n; }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		file := func(parts ...string) *obj.File { return compileWith(t, cxx, value+strings.Join(parts, "")) }
		start := func() (*Program, *Known) {
			p := ownNames(file(v, w))
			return p, p.Locals["a.cpp"][prefix()+"_ZL1v"]
		}
		kept := func(p *Program, k *Known, l *Patch, inits int) {
			t.Helper()
			if p.Locals["new.cpp"][prefix()+"_ZL1v"] != k || len(l.Inits) != inits {
				t.Errorf("v is %+v and was %+v; %d functions set up globals", p.Locals["new.cpp"][prefix()+"_ZL1v"], k, len(l.Inits))
			}
		}
		gone := Change{Source: "a.cpp"}

		p, k := start()
		kept(p, k, p.goes(t, gone, Change{Source: "new.cpp", New: file(v, w), Stray: true}), 0)
		again := Change{Source: "a.cpp", New: file("static V v(3);\nint fromNew() { return v.n; }\n"), Stray: true}
		user := Change{Source: "new.cpp", New: file(v, "int fromNew();\n", strings.Replace(w, "++w.n", "fromNew()", 1), "static V *used = &w;\n")}
		if l := p.goes(t, user, again); len(l.Inits) != 1 || !slices.Equal(l.Joined, []string{"a.cpp"}) {
			t.Errorf("a new file with the old name: %+v", l)
		}

		p, k = start()
		one := []Change{{Source: "a.cpp", New: file(w)}, {Source: "new.cpp", New: file(v), Stray: true}}
		added := []Change{gone, {Source: "new.cpp", New: file(v, w, more), Stray: true}}
		if !isClang(t, cxx) { // one function sets up all globals of a file
			p.fails(t, startupChanged, one...)
			p.fails(t, "which the program may be using too", added...)
			return
		}
		kept(p, k, p.goes(t, one...), 0)
		p, k = start()
		kept(p, k, p.goes(t, added...), 1)
	})
}

func TestMovedStartup(t *testing.T) {
	const holder = "struct Holder { template <class F> Holder(F f) : call([](int x) { return F(*(F *)nullptr)(x); }) { (void)f; } int (*call)(int); };\n"
	const lambda = holder + "static Holder held([](int x) { return x + 7001; });\nint f(int x) { return held.call(x); }\n"
	const function = "static int begin() { return 5; }\nstatic int n = begin();\nint f() { return ++n; }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		p := ownNames(compileWith(t, cxx, lambda))
		l := p.goes(t, Change{Source: "a.cpp"}, Change{Source: "new.cpp", New: compileWith(t, cxx, strings.Replace(lambda, "7001", "7101", 1)), Stray: true})
		if len(l.Inits) != 0 || len(l.Redirects) != 1 || len(l.Added) != 0 {
			t.Errorf("a global with a lambda that changed: %+v", l)
		}
		p = ownNames(compileWith(t, cxx, function))
		p.fails(t, "_ZL5beginv changed, and it only runs at startup", Change{Source: "a.cpp"}, Change{Source: "new.cpp", New: compileWith(t, cxx, strings.Replace(function, "return 5", "return 6", 1)), Stray: true})
	})
}

// The program may keep closures of a function that goes to another file.
func TestMovedLambdas(t *testing.T) {
	const use = "template <class F> static int use(F f) { return f(1); }\n"
	const one, two, three = "r += use([a](int x) { return x + a + 7001; });\n", "r += use([a](int x) { return x * a + 7002; });\n", "r += use([a](int x) { static int n; return ++n - a + x + 7003 + count; });\n"
	source := func(lambdas ...string) string {
		return use + "extern int count;\nint f(int a) { int r = 0;\n" + strings.Join(lambdas, "") + "return r; }\n"
	}
	changed := strings.Replace(two, "x * a + 7002", "x * a * 3 + 7102", 1)
	const front = "r += use([a](int x) { return x - a * 5 + 7004; });\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		old := "int count;\n" + source(one, two, three)
		for _, order := range []string{"renamed", "moved", "the old file first", "the new file first"} {
			for name, now := range map[string]string{"as it was": source(one, two, three), "one in front": source(front, one, two, three), "one less": source(two, three), "a change": source(front, one, changed, three)} {
				p := ownNames(compileWith(t, cxx, old))
				was, tables := marks(p.Objects["a.cpp"]), maps.Clone(p.Locals["a.cpp"])
				left := Change{Source: "a.cpp", New: compileWith(t, cxx, use+"int count;\n")}
				if order == "renamed" {
					left.New = nil
				}
				next := Change{Source: "new.cpp", New: compileWith(t, cxx, now)}
				switch order {
				case "the old file first":
					p.goes(t, left)
					p.goes(t, next)
				case "the new file first":
					p.goes(t, next)
					p.Fresh = map[string]bool{"new.cpp": true}
					p.goes(t, left)
				default:
					p.goes(t, left, next)
				}
				for m, id := range marks(p.Objects["new.cpp"]) {
					want, ok := was[m%100+7000]
					if m == 7102 && order == "the old file first" { // removed, and another one added
						ok = false
					}
					if !ok && slices.Contains(slices.Collect(maps.Values(was)), id) || ok && id != want {
						t.Errorf("%s, %s: the lambda %d is %s and was %s", order, name, m, id, want)
					}
				}
				for n, k := range p.Locals["new.cpp"] {
					if strings.HasSuffix(n, "E1n") && tables[n] != k {
						t.Errorf("%s, %s: the static in a lambda begins again", order, name)
					}
				}
			}
		}
	})
}

// Objects of a class in a namespace without a name keep their vtable.
func TestMovedClass(t *testing.T) {
	const source = "namespace { struct A { virtual int act() { return 1; } virtual ~A() {} }; }\nint f() { static A *a = new A; return a->act(); }\n"
	eachCompiler(t, func(t *testing.T, cxx string) {
		for change, patched := range map[string]string{"return 1; }": "", "return 2; }": "ZN12_GLOBAL__N_11A3actEv", "return 1; } virtual int more() { return 0; }": "refused"} {
			p := ownNames(compileWith(t, cxx, source))
			was := p.Locals["a.cpp"][prefix()+"_ZTVN12_GLOBAL__N_11AE"]
			gone, there := Change{Source: "a.cpp"}, Change{Source: "new.cpp", New: compileWith(t, cxx, strings.Replace(source, "return 1; }", change, 1)), Stray: true}
			if patched == "refused" {
				p.fails(t, "the virtual functions of a class changed", gone, there)
				continue
			}
			if l := p.goes(t, gone, there); symbols(l.Names()) != patched || was == nil || p.Locals["new.cpp"][prefix()+"_ZTVN12_GLOBAL__N_11AE"] != was {
				t.Errorf("%s: patched %q, the vtable is %+v and was %+v", change, l.Names(), p.Locals["new.cpp"][prefix()+"_ZTVN12_GLOBAL__N_11AE"], was)
			}
		}
	})
}
