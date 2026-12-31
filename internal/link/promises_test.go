package link

import (
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/decl"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func declared(f *obj.File, texts ...string) *obj.File {
	var files []*decl.File
	for _, t := range texts {
		files = append(files, decl.Read([]byte(t)))
	}
	f.Declared = decl.NewView(files)
	return f
}

// also adds the functions of another file to a program.
func (p *Program) also(source string, f *obj.File) {
	for i, a := range f.Atoms {
		p.table(source, a.Names[0].Global)[a.Name()] = &Known{Addr: 0x40a000 + uint64(i)*0x100, Size: a.Size}
	}
	p.Baseline(source, f)
}

// Old code relies on what a header said about a function in another file.
func TestPromises(t *testing.T) {
	const ends, returns = "__attribute__((noreturn)) void fail(int);", "void fail(int);"
	const other, more = "void other(int); void fail(int);", "void other(int, int); void fail(int);"
	const quiet, throws = "struct A { virtual void go() noexcept; };", "struct A { virtual void go(); };"
	for _, c := range []struct {
		name     string
		was, now string // declared in the header
		optimise bool
		calls    string
		pointer  bool
		callee   string
		apart    bool // the callee changes with the next save
		avoid    string
	}{
		{"it ended", ends, returns, true, "fail", false, "fail", false, "loop"},
		{"it ended, and later", ends, returns, true, "fail", false, "fail", true, "loop"},
		{"nothing changed", ends, ends, true, "fail", false, "fail", false, ""},
		{"it only ends now", returns, ends, false, "fail", false, "fail", false, ""},
		{"nothing calls it", ends, returns, true, "out", false, "fail", false, ""},
		{"another one changed", other, more, true, "fail other", false, "fail", false, ""},
		{"another parameter", "int fail(int);", "int fail(long);", true, "fail", false, "fail", false, "loop"},
		{"another parameter, unoptimised", "int fail(int);", "int fail(long);", false, "fail", false, "fail", false, ""},
		{"it ended, unoptimised", ends, returns, false, "fail", false, "fail", false, "loop"},
		{"it ended, unoptimised, and later", ends, returns, false, "fail", false, "fail", true, "loop"},
		{"a method", quiet, throws, true, "_ZN1A2goEv", false, "_ZN1A2goEv", false, "loop"},
		{"a method, unoptimised", quiet, throws, false, "_ZN1A2goEv", false, "_ZN1A2goEv", false, "loop"},
		{"a method, through a pointer", quiet, throws, true, "", true, "_ZN1A2goEv", false, "loop"},
		{"a method, through a pointer, unoptimised", quiet, throws, false, "", true, "_ZN1A2goEv", false, "loop"},
		{"another method", quiet, throws, true, "", true, "_ZN1A4stopEv", false, ""},
	} {
		for _, library := range []bool{false, true} {
			loop := func(v string) funcs {
				if c.pointer {
					v = "\x6a" + v + "\xff\xd0" // push it, call *%rax
				}
				return funcs{"loop": {body: v, calls: c.calls, global: true}}
			}
			callee := func(v string) *obj.File { return file(nil, funcs{c.callee: {body: v, global: true}}) }
			p := built(declared(file(nil, loop("1")), c.was), nil)
			p.Optimised[source] = c.optimise
			p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
			parts, home := []Part{{Program: p}}, 0
			if library {
				q := built(file(nil, nil), nil)
				parts, home = append(parts, Part{Program: q}), 1
			}
			parts[home].also("b.c", callee("1"))
			parts[0].Changes = []Change{{Source: source, New: declared(file(nil, loop("2")), c.now)}}
			change := Change{Source: "b.c", New: callee("2")}
			if c.apart {
				ps, err := Link(parts)
				if err != nil {
					t.Fatal(err)
				}
				if len(ps[0].Avoid) > 0 {
					t.Errorf("%s: %+v must not run yet", c.name, ps[0].Avoid)
				}
				for _, patch := range ps {
					live(patch)
				}
				parts[0].Changes = nil
			}
			parts[home].Changes = append(parts[home].Changes, change)
			ps, err := Link(parts)
			if err != nil {
				t.Fatal(err)
			}
			if got := names(ps[0].Avoid); got != c.avoid {
				t.Errorf("%s, in a library: %v: %q must not run, want %q", c.name, library, got, c.avoid)
			}
			if c.avoid != "" && ps[0].Avoid[0].From != p.Globals["loop"].Addr+1 {
				t.Errorf("%s: %+v must not run, and loop is at %+v", c.name, ps[0].Avoid, p.Globals["loop"])
			}
		}
	}

	was := file(nil, funcs{"loop": {body: "1", calls: "fail", global: true}, "g": {body: "1", global: true}})
	p := built(declared(was, ends), nil)
	p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
	p.also("b.c", file(nil, funcs{"fail": {body: "1", global: true}, "loop": {body: "1", global: true, weak: true}}))
	_, err := p.Link([]Change{{Source: source, New: declared(file(nil, funcs{"g": {body: "2", global: true}}), returns)}, {Source: "b.c", New: file(nil, funcs{"fail": {body: "2", global: true}, "loop": {body: "1", global: true, weak: true}})}})
	if err == nil || !strings.Contains(err.Error(), "the program may still call loop") {
		t.Errorf("a caller that is gone: %v", err)
	}
}

// A compiler may use the result of a function in another file again only if it
// is declared so.
func TestStaleFiles(t *testing.T) {
	const fixed = "__attribute__((const)) int rate(int);"
	loop := funcs{"loop": {body: "1", calls: "rate out", global: true}}
	through := funcs{"loop": {body: "1", calls: "mid out", global: true}, "mid": {result: true, calls: "rate"}}
	for _, c := range []struct {
		name, header string
		funcs        funcs
		changes      string
		optimise     bool
		avoid        string
	}{
		{"it's declared so", fixed, loop, "rate", true, "loop:rate"},
		{"it isn't", "int rate(int);", loop, "rate", true, ""},
		{"it calls what changes", fixed, loop, "deep", true, "loop:rate"},
		{"another function", fixed, loop, "beside", true, ""},
		{"through one of its own", fixed, through, "rate", true, "loop:mid mid:rate"},
		{"unoptimised", fixed, loop, "rate", false, ""},
	} {
		others := func(v string) *obj.File {
			all := funcs{"rate": {body: "1", calls: "deep", global: true}, "deep": {body: "1", calls: "rate", global: true}, "beside": {body: "1", global: true}}
			f := all[c.changes]
			f.body = v
			all[c.changes] = f
			return file(nil, all)
		}
		p := built(declared(file(nil, c.funcs), c.header), c.funcs)
		p.Optimised[source] = c.optimise
		p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
		p.also("b.c", others("1"))
		patch, err := p.Link([]Change{{Source: "b.c", New: others("2")}})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, s := range patch.Avoid {
			got = append(got, s.Name+":"+s.Result)
		}
		if got := strings.Join(got, " "); got != c.avoid {
			t.Errorf("%s: %q must not run, want %q", c.name, got, c.avoid)
		}
	}

	rate := func(v string) *obj.File { return file(nil, funcs{"rate": {body: v, global: true}}) }
	old := built(declared(file(nil, loop), fixed), loop)
	old.Lookup = func(string) (uint64, error) { return 0x400000, nil }
	old.also("b.c", rate("1"))
	for i, c := range []Change{{Source: source, New: declared(file(nil, funcs{"loop": {body: "2", global: true}}), fixed)}, {Source: "b.c", New: rate("2")}} {
		patch, err := old.Link([]Change{c})
		if err != nil {
			t.Fatal(err)
		}
		if got := names(patch.Avoid); got != []string{"", "loop"}[i] {
			t.Errorf("a caller that was replaced before, save %d: %q must not run", i+1, got)
		}
		live(patch)
	}

	was := funcs{"loop": {body: "1", calls: "tag out", global: true}, "tag": {result: true, calls: "printf"}}
	p := built(declared(file(nil, was), "[[gnu::pure]] int tag(void);"), was)
	p.Lookup = func(string) (uint64, error) { return 0x400000, nil }
	patch, err := p.Link([]Change{{Source: source, New: file(nil, funcs{"loop": was["loop"], "tag": {body: "2", result: true, calls: "printf"}})}})
	if err != nil || names(patch.Avoid) != "loop" {
		t.Errorf("a function of the file that is declared so: %v, %+v must not run", err, patch)
	}
}

// A pragma can have the compiler optimise only some functions of a file.
func TestFittedFunctions(t *testing.T) {
	is := func(loop, g string, global bool) *obj.File {
		f := file(nil, funcs{"loop": {body: loop, calls: "g", takes: "loop.cold", global: true}, "loop.cold": {body: "1"}, "plain": {body: loop, calls: "g h", global: true}, "g": {body: g, global: global}, "h": {body: "1"}})
		f.Defs["loop"].Atom.Fitted, f.Defs["g"].Atom.Fitted = true, true
		return f
	}
	for _, c := range []struct {
		name            string
		loop, g         string
		global          bool
		patched, avoids string
	}{
		{"its callee changes", "1", "2", false, "g loop", "loop"},
		{"a global one changes", "1", "2", true, "g loop", "loop"},
		{"it calls one that stays", "2", "1", false, "g loop plain", "loop"},
		{"it calls a global one that stays", "2", "1", true, "loop plain", ""},
	} {
		p := built(is("1", "1", c.global), nil)
		p.Optimised[source] = false
		link := func(loop, g, patched, avoids string) {
			t.Helper()
			patch, err := p.Link([]Change{{Source: source, New: is(loop, g, c.global)}})
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			var got []Span
			for _, r := range patch.Redirects {
				got = append(got, Span{Name: r.Name})
			}
			if names(got) != patched || names(patch.Avoid) != avoids {
				t.Errorf("%s: patched %s, want %s; not while in %s, want %s", c.name, names(got), patched, names(patch.Avoid), avoids)
			}
			patch.Commit()
		}
		link(c.loop, c.g, c.patched, c.avoids)
		link(c.loop, "3", "g", "loop")
	}
}

// A patch says where all pieces of the new code are.
func TestParts(t *testing.T) {
	is := func(v string) *obj.File {
		return file(nil, funcs{"f": {body: v, takes: "f.cold", global: true}, "f.cold": {body: v}, "f.cold.2": {body: v}})
	}
	p := built(is("1"), nil)
	if got := p.Parts(source, "f"); len(got) != 2 || got[0].Name != "f" || got[0].To <= got[0].From {
		t.Errorf("the program's: %+v", got)
	}
	patch, err := p.Link([]Change{{Source: source, New: is("2")}})
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for ; i < len(patch.Redirects) && patch.Redirects[i].Name != "f"; i++ {
	}
	if r := patch.Redirects[i]; len(r.Parts) != 1 || r.Parts[0].From < r.Body+r.ToSize && r.Parts[0].To > r.Body {
		t.Errorf("the new code's: %+v", patch.Redirects)
	}
}

// Without optimisation, a compiler leaves out what catches an exception if it
// sees that the functions there throw none.
func TestNewThrow(t *testing.T) {
	const step, loops = "static int step(int a) { return a * 3; }\n", "void loop(int n) { for (;;) { try { n += step(n); } catch (int) { n++; } } }\n"
	const head = "extern int out(int);\nextern \"C\" int plain(int);\nstruct Lock { int &n; ~Lock() { n--; } };\n"
	const lock = "for (;;) { Lock l{n}; n += step(n); }"
	eachCompiler(t, func(t *testing.T, cxx string) {
		clang := isClang(t, cxx)
		build := func(src string) *obj.File {
			if clang { // it compiles static functions last
				src = strings.ReplaceAll(src, "static ", "")
			}
			return builtBy(t, cxx, head+src)
		}
		aligned := "" // what doesn't align the stack for step yet
		if !clang && runtime.GOARCH == "amd64" {
			aligned = "_Z4loopi"
		}
		for _, c := range []struct{ name, loop, step, avoid string }{
			{"throw", loops, "static int step(int a) { if (a > 9) throw a; return a * 3; }\n", "_Z4loopi"},
			{"through another", loops, "static int more(int a) { if (a > 9) throw a; return a; }\nstatic int step(int a) { return more(a) * 3; }\n", "_Z4loopi"},
			{"another file", loops, "static int step(int a) { return out(a); }\n", "_Z4loopi"},
			{"a pointer", loops, "int (*to)(int);\nstatic int step(int a) { return to(a); }\n", "_Z4loopi"},
			{"a C function", loops, "static int step(int a) { return plain(a); }\n", aligned},
			{"beside another file", "void loop(int n) { for (;;) n = step(out(n)); }\n", "static int step(int a) { return plain(a); }\n", ""},
			{"large", "void loop(int n) { char b[20000]; for (;;) { b[n] = 1; n = step(b[n + 1]); } }\n", "static int step(int a) { return plain(a); }\n", ""},
			{"nothing new", loops, "static int step(int a) { return a * 4; }\n", ""},
			{"nothing catches", "void loop(int n) { for (;;) n += step(n); }\n", "static int step(int a) { throw a; }\n", aligned},
			{"a destructor", "void loop(int n) { " + lock + " }\n", "static int step(int a) { throw a; }\n", "_Z4loopi"},
			{"a destructor in main", "int main() { int n = 1; " + lock + " }\n", "static int step(int a) { throw a; }\n", ""},
		} {
			for _, later := range []bool{false, true} {
				p := linked(build(step + c.loop))
				loop := c.loop
				if later {
					loop = strings.Replace(loop, "for", "n++; for", 1)
					patch, err := p.Link([]Change{{Source: "a.cpp", New: build(step + loop)}})
					if err != nil || len(patch.Avoid) > 0 {
						t.Fatalf("%s: %v, %+v", c.name, err, patch)
					}
					patch.Commit()
					if len(p.Old()) > 0 {
						t.Errorf("%s: waits for %s", c.name, names(p.Old()))
					}
				}
				patch, err := p.Link([]Change{{Source: "a.cpp", New: build(c.step + loop)}})
				if err != nil {
					t.Errorf("%s: %v", c.name, err)
				} else if got := strings.TrimPrefix(names(patch.Avoid), prefix()); got != c.avoid {
					t.Errorf("%s, later %v: not while in %q, want %q", c.name, later, got, c.avoid)
				}
				for _, o := range p.old {
					p.Done(o.spans[0].From)
				}
				if len(p.old) > 0 {
					t.Errorf("%s: %d are kept", c.name, len(p.old))
				}
			}
		}
	})
}

func TestReturnsNow(t *testing.T) {
	eachCompiler(t, func(t *testing.T, cxx string) {
		is := func(stop string) *obj.File {
			return builtBy(t, cxx, "extern int out(int);\n__attribute__((optimize(\"O2\"))) static int stop(int n) { "+stop+" }\nint loop(int n) { for (;;) if (n > 9) n += stop(n); }\n")
		}
		p := linked(is("for (;;) out(n);"))
		if !p.Objects["a.cpp"].Defs[prefix()+"_ZL4stopi"].Atom.Fitted {
			return // clang has no such attribute
		}
		for _, c := range [][2]string{{"for (;;) out(n + 1);", ""}, {"return out(n);", "_Z4loopi"}} {
			patch, err := p.Link([]Change{{Source: "a.cpp", New: is(c[0])}})
			if err != nil || strings.TrimPrefix(names(patch.Avoid), prefix()) != c[1] {
				t.Errorf("%s: %v, not while in %s, want %s", c[0], err, names(patch.Avoid), c[1])
			}
		}
	})
}
