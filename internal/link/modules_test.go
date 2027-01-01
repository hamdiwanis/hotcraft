package link

import (
	"cmp"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func compile(t *testing.T, src string) *obj.File {
	t.Helper()
	return object(t, compilers()[runtime.GOOS][0], src)
}

func prefix() string {
	if runtime.GOOS == "darwin" {
		return "_"
	}
	return ""
}

func programAt(f *obj.File, at uint64) *Program {
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{"a.c": {}}, Objects: map[string]*obj.File{}, Partial: map[string]bool{},
		Page: 4096, Code: at + 1<<20, CodeEnd: at + 2<<20, DataAt: at + 2<<20, DataEnd: at + 3<<20, JumpSize: hostJump(), Sizeless: runtime.GOOS == "darwin",
		Lookup: func(string) (uint64, error) { return 0, nil }}
	for n, s := range f.Defs {
		if s.Atom != nil && s.Global {
			p.Globals[n] = &Known{Addr: at, Size: 64}
			at += 64
		}
	}
	p.Baseline("a.c", f)
	return p
}

func TestAllModulesOrNone(t *testing.T) {
	old := compile(t, "int f(void) { return 1; }")
	good := compile(t, "int f(void) { return 2; }")
	bad := compile(t, "static __thread int fresh; int f(void) { return fresh; }")
	a, b := programAt(old, 1<<30), programAt(old, 1<<30+1<<24)
	ps, err := Link([]Part{{a, []Change{{Source: "a.c", New: good}}}, {b, []Change{{Source: "a.c", New: bad}}}})
	var re *Restart
	if !errors.As(err, &re) || ps != nil {
		t.Fatalf("one of two can't be patched: %v, %v", ps, err)
	}
	ps, err = Link([]Part{{a, []Change{{Source: "a.c", New: good}}}, {b, []Change{{Source: "a.c", New: good}}}})
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range []*Program{a, b} {
		k := p.Globals[prefix()+"f"]
		if r := ps[i].Redirects; len(r) != 1 || r[0].At != k.Addr || r[0].To < p.Code || r[0].To >= p.CodeEnd {
			t.Errorf("module %d: %+v", i, r)
		}
	}
}

// The loader has sent calls of g to another module.
// A library has no memory for new code before its first patch.
func TestNewPoolOfOne(t *testing.T) {
	change := []Change{{Source: "a.c", New: compile(t, "int more = 3; int f(void) { return more; }")}}
	a, b := programAt(compile(t, "int f(void) { return 1; }"), 1<<30), programAt(compile(t, "int f(void) { return 1; }"), 1<<30+1<<24)
	left := [4]uint64{a.Code, a.CodeEnd, a.DataAt, a.DataEnd}
	b.Code, b.CodeEnd, b.DataAt, b.DataEnd = 0, 0, 0, 0
	a.NewPool = func(*Program, uint64) error { return errors.New("a has enough") }
	asked := 0
	b.NewPool = func(q *Program, need uint64) error {
		asked++
		q.Code, q.CodeEnd, q.DataAt, q.DataEnd = 5<<28, 5<<28+need, 6<<28, 6<<28+need
		return nil
	}
	ps, err := Link([]Part{{a, change}, {b, change}})
	if err != nil {
		t.Fatal(err)
	}
	if asked != 1 || ps[1].CodeAddr != 5<<28 || ps[1].DataAddr != 6<<28 || len(ps[1].Redirects) != 1 {
		t.Errorf("asked %d times, %+v", asked, ps[1])
	}
	if ps[0].CodeAddr != left[0] || left != [4]uint64{a.Code, a.CodeEnd, a.DataAt, a.DataEnd} {
		t.Errorf("the other one: %+v", ps[0])
	}
	for _, p := range ps {
		p.Commit()
	}
	if a.Globals[prefix()+"more"].Addr == b.Globals[prefix()+"more"].Addr {
		t.Error("both have the same new variable")
	}
}

// Loops that go on in new code need memory too.
func TestNewPoolForLoops(t *testing.T) {
	f := compile(t, "int f(int n) { while (n > 9) n--; return n; }")
	p := programAt(f, 1<<30)
	p.CodeEnd = p.Code
	at := uint64(5 << 28)
	p.NewPool = func(q *Program, need uint64) error {
		if need > 1<<20 {
			return errors.New("no more")
		}
		q.Code, q.CodeEnd, q.DataAt, q.DataEnd = at, at+need, at+1<<24, at+1<<24+need
		at += 1 << 26
		return nil
	}
	patch, copied, err := Copy([]*Program{p}, p, "a.c", f, f.Defs[prefix()+"f"].Atom)
	if err != nil || copied != 5<<28 || patch.CodeAddr != copied {
		t.Fatalf("a copy at %#x: %v", copied, err)
	}
	patch.Spend()
	code, flag, err := p.Room(64 << 10)
	if err != nil || code != 5<<28+1<<26 || flag < code || p.Code != code+64<<10 || p.DataAt != flag+8 {
		t.Errorf("room at %#x, %#x: %v", code, flag, err)
	}
	was := p.Code
	if _, _, err := p.Room(2 << 20); err == nil || err.Error() != "no more" || p.Code != was {
		t.Errorf("no memory: %v", err)
	}
}

func TestBound(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("reads x86-64 code")
	}
	src := "int g(void) { return 1; } int f(void) { return g() + 1; }"
	p := programAt(compile(t, src), 1<<30)
	p.Globals["g"].Bind = "g"
	p.Bound = func(name string, own uint64) (uint64, error) { return own + 1<<20, nil }
	ps, err := p.Link([]Change{{Source: "a.c", New: compile(t, strings.Replace(src, "+ 1", "+ 2", 1))}})
	if err != nil {
		t.Fatal(err)
	}
	want := p.Globals["g"].Addr + 1<<20
	for i, c := range ps.Code[:len(ps.Code)-4] {
		if c == 0xe8 && ps.CodeAddr+uint64(i)+5+uint64(int32(le.Uint32(ps.Code[i+1:]))) == want {
			return
		}
	}
	t.Errorf("no call of the other module's g in % x", ps.Code)
}

// Another module would go on using a variable where it was.
func TestMoved(t *testing.T) {
	src := "int hero; int f(void) { return hero; }"
	hero := prefix() + "hero"
	move := func(p *Program) Part {
		f := compile(t, src)
		return Part{p, []Change{{Source: "a.c", New: f, Carry: true, Fresh: []*obj.Atom{f.Defs[hero].Atom}}}}
	}
	refused := func(ps []*Patch, err error) {
		t.Helper()
		if !errors.As(err, new(*Restart)) || !strings.Contains(err.Error(), "hero has moved") {
			t.Errorf("%v, %v", ps, err)
		}
	}
	a := programAt(compile(t, src), 1<<30)
	user := programAt(compile(t, "extern int hero; int g(void) { return hero; }"), 1<<30+1<<24)
	refused(Link([]Part{move(a), {user, nil}}))

	twin := programAt(compile(t, src), 1<<30+1<<25)
	twin.Globals[hero].Bind = hero
	bound := a.Globals[hero].Addr
	twin.Bound = func(string, uint64) (uint64, error) { return bound, nil }
	refused(Link([]Part{move(a), {twin, nil}}))
	bound = twin.Globals[hero].Addr
	ps, err := Link([]Part{move(a), move(twin)})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if len(p.Redirects) != 1 {
			t.Errorf("the function that uses the variable has no new version: %+v", p)
		}
		p.Commit()
	}
	if at := a.Globals[hero].Addr; at < a.Code {
		t.Errorf("the variable is still at %#x", at)
	}
	refused(Link([]Part{{a, nil}, {twin, nil}, {user, nil}})) // loaded later
}

// Another module has the destructor of what stays behind.
func TestMovedDestructor(t *testing.T) {
	src := `int __cxa_atexit(void (*)(void *), void *, void *);
int hero;
void kill(void *p) { *(int *)p = 0; }
void setup(void) { __cxa_atexit(kill, &hero, 0); }`
	hero, kill := prefix()+"hero", prefix()+"kill"
	f := compile(t, src)
	a, b := programAt(f, 1<<30), programAt(f, 1<<30+1<<24)
	for _, p := range []*Program{a, b} {
		p.Lookup = func(string) (uint64, error) { return 1 << 30, nil }
	}
	b.Globals[kill].Bind = kill
	b.Bound = func(string, uint64) (uint64, error) { return a.Globals[kill].Addr, nil }
	parts := []Part{{a, nil}, {b, []Change{{Source: "a.c", New: f, Carry: true, Fresh: []*obj.Atom{f.Defs[hero].Atom}}}}}
	if _, err := Link(parts); err == nil || !strings.Contains(err.Error(), "hero would be destroyed by code of another library") {
		t.Errorf("b can be closed: %v", err)
	}
	b.Lasting = true
	ps, err := Link(parts)
	if err != nil {
		t.Fatal(err)
	}
	if r := ps[0].Redirects; len(r) != 1 || r[0].At != a.Globals[kill].Addr || r[0].To == r[0].Body {
		t.Errorf("a's destructor doesn't leave b's object alone: %+v", r)
	}
}

func apart(goos, file string, f *obj.File, by uint64) *Program {
	p := started(goos, map[string]*obj.File{file: f})
	for _, t := range []map[string]*Known{p.Globals, p.Locals[file]} {
		for _, k := range t {
			k.Addr += by
		}
	}
	for _, at := range []*uint64{&p.Code, &p.CodeEnd, &p.DataAt, &p.DataEnd} {
		*at += by
	}
	return p
}

// A new variable of a file that is in the program and in a library: the loader
// would have both use the program's.
func TestNewInBoth(t *testing.T) {
	t.Parallel()
	const old = "int f(void) { return 1; }"
	for goos, cc := range compilers() {
		for _, cc := range cc {
			for text, one := range map[string]bool{
				"int n; int f(void) { return ++n; }":                                         goos == "linux",
				"__attribute__((weak)) int n; int f(void) { return ++n; }":                   true,
				"static int n; int f(void) { return ++n; }":                                  false,
				"__attribute__((visibility(\"hidden\"))) int n; int f(void) { return ++n; }": false,
			} {
				t.Run(text+"/"+cc[0]+" "+goos, func(t *testing.T) {
					t.Parallel()
					var mods []*Program
					for i := range uint64(2) {
						p := apart(goos, "a.c", object(t, cc, old), i<<24)
						p.First, p.Lasting, p.Scope = goos == "linux", true, Scope(i)
						mods = append(mods, p)
					}
					for _, text := range []string{text, strings.Replace(text, "++", "--", 1)} {
						var parts []Part
						for _, p := range mods {
							parts = append(parts, Part{p, []Change{{Source: "a.c", New: object(t, cc, text)}}})
						}
						ps, err := Link(parts)
						if err != nil {
							t.Fatal(err)
						}
						for i, p := range ps {
							if p.Commit(); len(p.Redirects) != 1 {
								t.Errorf("module %d: %+v", i, p.Redirects)
							}
						}
						at := map[uint64]bool{}
						for _, p := range mods {
							for _, t := range []map[string]*Known{p.Globals, p.Locals["a.c"]} {
								if k := cmp.Or(t["n"], t["_n"]); k != nil {
									at[k.Addr] = true
								}
							}
						}
						if want := map[bool]int{true: 1, false: 2}[one]; len(at) != want {
							t.Errorf("the variable is at %d places, want %d", len(at), want)
						}
					}
				})
			}
		}
	}
}

// Two modules each have their own a.c. The first is the program.
func TestOddModules(t *testing.T) {
	for _, e := range []struct {
		name     string
		file     string    // the library's source, a.c if empty
		old, new [2]string // of the program and the library, or "" for no change
		shared   string    // the library's function that the loader has taken the program's for
		another  string    // who else has what
		late     bool
		refused  string
		patched  [2]string
		elf      bool
	}{
		{name: "new, and the program uses the one of a library", old: [2]string{"int rand(void); int f(void) { return rand(); }", "int g(void) { return 1; }"},
			new: [2]string{1: "int g(void) { return 1; } int rand(void) { return 2; }"}, refused: "rand is in a.c now, and the program uses the one of a library"},
		{name: "new and hidden", old: [2]string{"int rand(void); int f(void) { return rand(); }", "int g(void) { return 1; }"},
			new: [2]string{1: "__attribute__((visibility(\"hidden\"))) int rand(void) { return 2; } int g(void) { return rand(); }"}, patched: [2]string{1: "g"}, elf: true},
		{name: "new in a library that is loaded later", late: true, old: [2]string{"int rand(void); int f(void) { return rand(); }", "int g(void) { return 1; }"},
			new: [2]string{1: "int rand(void) { return 2; } int g(void) { return rand(); }"}, patched: [2]string{1: "g"}},
		{name: "new, and another module has it", old: [2]string{"int f(void) { return 1; }", "int g(void) { return 1; }"},
			new: [2]string{1: "int h(void) { return 2; } int g(void) { return h(); }"}, another: "h", refused: "h is in a.c now, and libother.so has one too"},
		{name: "new in both", old: [2]string{"int f(void) { return 1; }", "int f(void) { return 1; }"},
			new: [2]string{"int h(void) { return 2; } int f(void) { return h(); }", "int h(void) { return 2; } int f(void) { return h(); }"}, another: "h", patched: [2]string{"f", "f"}},
		{name: "gone, and another module has it", old: [2]string{"int f(void) { return 1; }", "int h(void) { return 2; } int g(void) { return h(); }"},
			new: [2]string{1: "int h(void); int g(void) { return h() + 1; }"}, another: "h", refused: "h isn't in a.c any more, and libother.so has one too"},
		{name: "gone", old: [2]string{"int f(void) { return 1; }", "int h(void) { return 2; } int g(void) { return h(); }"},
			new: [2]string{1: "int g(void) { return 1; }"}, patched: [2]string{1: "g"}},
		{name: "a copy that isn't used", file: "b.c", old: [2]string{"int h(void) { return 1; }", "int g(void) { return 1; } int h(void) { return 1; }"}, shared: "h",
			new: [2]string{1: "int g(void) { return 2; } int h(void) { return 2; }"}, refused: "the program itself has h too, and the loader took that one"},
		{name: "a copy of an inline function", file: "b.c", old: [2]string{"__attribute__((weak)) int h(void) { return 1; }", "__attribute__((weak)) int h(void) { return 1; }"}, shared: "h",
			new: [2]string{"__attribute__((weak)) int h(void) { return 2; }", "__attribute__((weak)) int h(void) { return 2; }"}, patched: [2]string{"h", "h"}},
		{name: "both copies", old: [2]string{"int h(void) { return 1; }", "int h(void) { return 1; }"}, shared: "h",
			new: [2]string{"int h(void) { return 2; }", "int h(void) { return 2; }"}, patched: [2]string{"h", "h"}},
		{name: "wrapped by another module", old: [2]string{"int __real_h(void); int __wrap_h(void) { return 2; }", "int h(void); int g(void) { return h(); }"},
			new: [2]string{1: "int h(void); int g(void) { return h() + 1; }"}, refused: "--wrap", elf: true},
		{name: "calls a new ifunc of the program", old: [2]string{"int f(void) { return 1; }", "int g(void) { return 1; }"},
			new:     [2]string{"int f(void) { return 1; } static int one(void) { return 1; } static void *pick(void) { return one; } int h(void) __attribute__((ifunc(\"pick\")));", "int h(void); int g(void) { return h(); }"},
			refused: "h is one of several", elf: true},
		{name: "a place that isn't the same in all threads", late: true, old: [2]string{"int f(void) { return 1; }", "static __thread __attribute__((tls_model(\"initial-exec\"))) int n; int g(void) { return ++n; }"},
			new: [2]string{1: "static __thread __attribute__((tls_model(\"initial-exec\"))) int n; int g(void) { return --n; }"}, refused: "doesn't know where the thread-local variable", elf: true},
	} {
		for goos, cc := range compilers() {
			if goos == "darwin" && e.elf {
				continue
			}
			for _, cc := range cc {
				t.Run(e.name+"/"+cc[0]+" "+goos, func(t *testing.T) {
					t.Parallel()
					var parts []Part
					for i, src := range e.old {
						file := "a.c"
						if i == 1 {
							file = cmp.Or(e.file, file)
						}
						p := apart(goos, file, object(t, cc, src), uint64(i)<<24)
						p.First, p.Lasting, p.Late = goos == "linux", i == 0 || !e.late, i == 1 && e.late
						p.Another = func(n string, _ bool) (string, error) {
							if strings.TrimLeft(n, "_") == e.another {
								return "libother.so", nil
							}
							return "", nil
						}
						parts = append(parts, Part{Program: p})
						if e.new[i] != "" {
							parts[i].Changes = []Change{{Source: file, New: object(t, cc, e.new[i])}}
						}
					}
					for n, k := range parts[1].Globals {
						if e.shared != "" && strings.TrimLeft(n, "_") == e.shared {
							k.Bind = n
							parts[1].Bound = func(string, uint64) (uint64, error) { return parts[0].Globals[n].Addr, nil }
						}
					}
					ps, err := Link(parts)
					if e.refused != "" {
						if !errors.As(err, new(*Restart)) || !strings.Contains(strings.ReplaceAll(err.Error(), "_", ""), strings.ReplaceAll(e.refused, "_", "")) {
							t.Fatalf("%v, want %q", err, e.refused)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					for i, p := range ps {
						if got := strings.ReplaceAll(strings.Join(p.Names(), " "), "_", ""); got != e.patched[i] {
							t.Errorf("patched %q in module %d, want %q", got, i, e.patched[i])
						}
					}
				})
			}
		}
	}
}
