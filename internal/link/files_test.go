package link

import (
	"cmp"
	"errors"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func cfile(t *testing.T, src string) *obj.File {
	t.Helper()
	cc := strings.Fields(cmp.Or(os.Getenv("CC"), "cc")) // "clang -target arm64-apple-macos13" makes objects for a Mac
	o, err := compiled("a.c", src, append(cc, "-g", "-ffunction-sections", "-fdata-sections", "-fPIC")...)
	if err != nil {
		t.Fatal(err)
	}
	f, err := obj.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// running makes a program of files, with everything in them but what is named.
func running(t *testing.T, files map[string]string, without ...string) *Program {
	t.Helper()
	p := &Program{Globals: map[string]*Known{}, Locals: map[string]map[string]*Known{}, Objects: map[string]*obj.File{}, Partial: map[string]bool{}, Fresh: map[string]bool{},
		Page: 4096, Code: 1 << 20, CodeEnd: 2 << 20, DataAt: 2 << 20, DataEnd: 3 << 20, JumpSize: hostJump(), Sizeless: runtime.GOOS == "darwin"}
	p.Lookup = func(name string) (uint64, error) {
		if name == "library" || name == "_library" {
			return 9 << 20, nil
		}
		return 0, nil
	}
	addr := uint64(4096)
	for src, text := range files {
		f := cfile(t, text)
		for _, a := range f.Atoms {
			for _, n := range a.Names {
				if !slices.Contains(without, strings.TrimLeft(n.Name, "_")) {
					p.table(src, n.Global)[n.Name] = &Known{Addr: addr + n.Off, Size: 64}
				}
			}
			addr += 64
		}
		p.Baseline(src, f)
	}
	return p
}

func symbols(in []string) string {
	var out []string
	for _, n := range in {
		out = append(out, strings.TrimLeft(n, "_"))
	}
	return strings.Join(out, " ")
}

func (p *Program) live(t *testing.T, changes ...Change) *Patch {
	t.Helper()
	l, err := p.Link(changes)
	if err != nil {
		t.Fatal(err)
	}
	l.Keep()
	l.Commit()
	return l
}

func refused(t *testing.T, p *Program, why string, changes ...Change) *Restart {
	t.Helper()
	_, err := p.Link(changes)
	var re *Restart
	if !errors.As(err, &re) || !strings.Contains(err.Error(), why) {
		t.Errorf("%v, want %q", err, why)
	}
	return re
}

const (
	mainC  = "int f(void); int main(void) { return f(); }\n"
	callsG = "int f(void); int g(void); int main(void) { return f() + g(); }\n"
	fileF  = "static int n = 5; static int next(void) { return ++n; } int f(void) { static int m; return next() + ++m; }\n"
)

func TestSpareFiles(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": fileF, "idle.c": "int g(void) { return 1; }\n"}, "g")
	if !p.Shelve("idle.c") || p.Shelve("f.c") {
		t.Fatalf("spare: %v", p.Spare)
	}
	l := p.live(t, Change{Source: "idle.c", New: cfile(t, "int g(void) { return 2; }\n")})
	if len(l.Redirects)+len(l.Joined)+len(l.Idle) > 0 {
		t.Errorf("nothing uses it: %+v", l)
	}

	// Two files can't both have it, and one that repeats a part of the program can't be in it.
	two := Change{Source: "two.c", New: cfile(t, "int g(void) { return 3; }\n"), Stray: true}
	refused(t, p, "g is in idle.c and two.c", Change{Source: "main.c", New: cfile(t, callsG)}, two)
	delete(p.Spare, "idle.c")
	test := Change{Source: "test.c", New: cfile(t, "int g(void) { return 3; } int main(void) { return g(); }\n"), Stray: true}
	if re := refused(t, p, "test.c defines it, but also ", Change{Source: "main.c", New: cfile(t, callsG)}, test); re != nil && symbols(re.Missing) != "g" {
		t.Errorf("missing: %q", re.Missing)
	}
	l = p.live(t, Change{Source: "main.c", New: cfile(t, callsG)}, two, test)
	if symbols(l.Names()) != "main" || symbols(l.Added) != "g" || !slices.Equal(l.Joined, []string{"two.c"}) {
		t.Errorf("%+v", l)
	}
	if p.Objects["two.c"] == nil || p.Spare["test.c"] != nil {
		t.Errorf("objects %v, spare %v", p.Objects, p.Spare)
	}
	l = p.live(t, Change{Source: "two.c", New: cfile(t, "int g(void) { return 4; } int later(void) { return 5; }\n")})
	if symbols(l.Names()) != "g" || symbols(l.Idle) != "later" {
		t.Errorf("patched %q, idle %q", l.Names(), l.Idle)
	}
}

// Functions can move between the files of a library, but a new file can't join it.
func TestFilesOfLibrary(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": fileF, "b.c": "int b(void) { return 1; }\n"})
	p.Library = true
	l := p.live(t, Change{Source: "f.c", New: cfile(t, "int x;\n")}, Change{Source: "b.c", New: cfile(t, fileF+"int b(void) { return 1; }\n")})
	if len(l.Redirects) > 0 || !slices.Equal(l.Moves, []Move{{"f.c", "b.c"}}) {
		t.Errorf("patched %q, moves %v", l.Names(), l.Moves)
	}
	l = p.live(t, Change{Source: "b.c", New: cfile(t, strings.Replace(fileF, "++m", "--m", 1)+"int b(void) { return 1; }\n")})
	if symbols(l.Names()) != "f" {
		t.Errorf("patched %q", l.Names())
	}

	exe := running(t, map[string]string{"app.c": "int own(void) { return 1; }\n"})
	new := Change{Source: "new.c", New: cfile(t, "int g(void) { return 2; }\n"), Stray: true}
	_, err := Link([]Part{{exe, []Change{new}}, {p, []Change{{Source: "main.c", New: cfile(t, callsG)}}}})
	var re *Restart
	if !errors.As(err, &re) || len(re.Missing) > 0 || !re.Futile() || !strings.Contains(err.Error(), "hotcraft can't add one to a library") {
		t.Errorf("%#v", err)
	}
}

// A new file with a function that a library has too.
func TestLibraryName(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": fileF})
	call := Change{Source: "main.c", New: cfile(t, "int f(void); int library(void); int main(void) { return f() + library(); }\n")}
	own := cfile(t, "int library(void) { return 3; }\n")
	refused(t, p, "in own.c, and in a library too", call, Change{Source: "own.c", New: own, Stray: true})
	if l, err := p.Link([]Change{call, {Source: "own.c", New: own, Stray: true, Old: true}}); err != nil || len(l.Joined) > 0 {
		t.Errorf("%+v, %v", l, err)
	}
	p.Spare = map[string]*obj.File{"own.c": own} // it was there when the program was built
	if l := p.live(t, call); len(l.Joined) > 0 || symbols(l.Libs) != "library" {
		t.Errorf("%+v", l)
	}
}

// Another program's function of the same name isn't where a lost one went.
func TestOldFile(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": fileF})
	mock := Change{Source: "mock.c", New: cfile(t, "int f(void) { return -1; }\n"), Stray: true, Old: true}
	l := p.live(t, Change{Source: "f.c", New: cfile(t, "int x;\n")}, mock)
	if len(l.Redirects)+len(l.Moves) > 0 || symbols(l.Lost) != "f" {
		t.Errorf("%+v", l)
	}
	mock.Old = false
	if l = p.live(t, mock); symbols(l.Names()) != "f" {
		t.Errorf("a file that was saved since: %+v", l)
	}
}

func TestNewFileStartup(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": fileF})
	g := cfile(t, "static int n; __attribute__((constructor)) static void begin(void) { n = 3; }\nint g(void) { return n; }\n")
	refused(t, p, "a function that runs at startup was added: ", Change{Source: "main.c", New: cfile(t, callsG)}, Change{Source: "g.c", New: g, Stray: true})
}

// Whether a variable or a function is static says nothing about its value.
func TestLinkage(t *testing.T) {
	const static, global = "static int n = 5; static int m; int f(void) { return ++n + ++m; }\n", "int n = 5; int m; int f(void) { return ++n + ++m; }\n"
	for _, c := range [][2]string{{static, global}, {global, static}} {
		p := running(t, map[string]string{"main.c": mainC, "f.c": c[0]})
		was := map[uint64]bool{}
		for _, table := range []map[string]*Known{p.Globals, p.Locals["f.c"]} {
			for _, k := range table {
				was[k.Addr] = true
			}
		}
		l := p.live(t, Change{Source: "f.c", New: cfile(t, c[1])})
		if n := symbols(l.Names()); n != "f" && n != "" || len(l.Kept) > 0 { // f may have the same code
			t.Errorf("%+v", l)
		}
		for _, table := range []map[string]*Known{p.Globals, p.Locals["f.c"]} {
			for n, k := range table {
				if !was[k.Addr] {
					t.Errorf("a new copy of %s", n)
				}
			}
		}
	}

	// A function with the name that a variable had isn't that variable.
	p := running(t, map[string]string{"main.c": mainC, "f.c": static})
	n := p.Locals["f.c"][find(p.Locals["f.c"], "n")]
	p.live(t, Change{Source: "f.c", New: cfile(t, "static int n(void) { return 5; } int f(void) { return n(); }\n")})
	if now := p.Locals["f.c"][find(p.Locals["f.c"], "n")]; now == n {
		t.Error("the variable n was taken for the function")
	}
}

// A variable that starts anew must not get the memory of its old layout.
func TestLinkageAndLayout(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": "static struct { int a; } n = {5}; int f(void) { return n.a; }\n"})
	f := cfile(t, "struct { int b, a; } n = {0, 5}; int f(void) { return n.a; }\n")
	var n []*obj.Atom
	for _, a := range f.Atoms {
		if strings.TrimLeft(a.Name(), "_") == "n" {
			n = append(n, a)
		}
	}
	refused(t, p, "whether it is static, in the same save", Change{Source: "f.c", New: f, Carry: true, Fresh: n})
}

// A spare file's hooks come with it, and not before.
func TestSpareHooks(t *testing.T) {
	p := running(t, map[string]string{"main.c": mainC, "f.c": fileF})
	g := cfile(t, "int g(void) { return 1; } void hook(void) {}\n")
	c := Change{Source: "g.c", New: g}
	for _, a := range g.Atoms {
		if strings.TrimLeft(a.Name(), "_") == "hook" {
			c.Keep = []string{a.Name()}
		}
	}
	if l := p.live(t, c); len(l.Joined) > 0 {
		t.Errorf("%+v", l)
	}
	if l := p.live(t, Change{Source: "main.c", New: cfile(t, callsG)}, c); p.Globals[c.Keep[0]] == nil || len(l.Joined) != 1 {
		t.Errorf("%+v", l)
	}
}

func find(table map[string]*Known, name string) string {
	for n := range table {
		if strings.TrimLeft(n, "_") == name {
			return n
		}
	}
	return ""
}

func TestPlain(t *testing.T) {
	for _, same := range [][]string{
		{"counter", "_counter", "_ZL7counter", "__ZL7counter", "_ZN12_GLOBAL__N_17counterE", "_ZN12_GLOBAL__N_1L7counterE"},
		{"_ZN2ns7counterE", "_ZN2nsL7counterE", "_ZN2ns12_GLOBAL__N_17counterE", "_ZN2ns12_GLOBAL__N_1L7counterE"},
		{"_ZL6helperv", "_Z6helperv"},
		{"_ZZL6helpervE1n", "_ZZ6helpervE1n"},
	} {
		for _, n := range same {
			if Bare(n) != Bare(same[0]) {
				t.Errorf("%s: %q, and %s: %q", n, Bare(n), same[0], Bare(same[0]))
			}
		}
	}
	if Bare("_ZN2ns7counterE") == Bare("counter") {
		t.Error("the namespace doesn't count")
	}
}

// What a file that joins the program, or takes over functions, must not do.
func TestNewFileOdd(t *testing.T) {
	t.Parallel()
	const g = "int g(void) { return 1; }\n"
	const weakH = "__attribute__((weak)) int h(void) { return 1; } int f(void) { return h(); }\n"
	const twoN = "int f(void) { int a; { static int n; a = ++n; } { static int n = 1; a += ++n; } return a; }\n"
	for _, c := range []struct {
		name, was, now, new string
		patched, kept, why  string
		elf                 bool
	}{
		{name: "replaces a weak one", was: weakH, new: g + "int h(void) { return 2; }\n", patched: "h main"},
		{name: "replaces a weak variable", was: "__attribute__((weak)) int v = 1; int f(void) { return v; }\n", new: "int v = 2; int g(void) { return v; }\n", patched: "main", kept: "v"},
		{name: "replaces a small variable", was: "__attribute__((weak)) int v[2]; int f(void) { return v[0]; }\n", new: "int v[200]; int g(void) { return v[100]; }\n", why: "the size of v changed", elf: true},
		{name: "replaces a weak one that changed", was: weakH, now: strings.Replace(weakH, "return 1", "return 3", 1), new: g + "int h(void) { return 2; }\n", why: "h changed, and is in new.c too now"},
		{name: "a weak one that nobody had", was: "__attribute__((weak)) int w(void); int f(void) { return w ? w() : 0; }\n", new: g + "int w(void) { return 1; }\n", why: "linked without w", elf: true},
		{name: "one of a library", was: "int library(void); int f(void) { return library(); }\n", new: g + "int library(void) { return 1; }\n", why: "library is in new.c now, and the program uses the one of a library"},
		{name: "one of two names", was: "int f(void) { return 1; } int h(void) __attribute__((alias(\"f\")));\n", now: "int h(void) { return 1; }\n", new: g + "int f(void) { return 2; }\n", why: "stands for something else now (an alias)", elf: true},
		{name: "a name for two", was: "int f(void) { return 1; } int h(void) { return 2; }\n", now: "int x;\n", new: g + "int f(void) { return 2; } int h(void) __attribute__((alias(\"f\")));\n", why: "stands for something else now (an alias)", elf: true},
		{name: "both names", was: "int f(void) { return 1; } int h(void) __attribute__((alias(\"f\")));\n", now: "int x;\n", new: g + "int f(void) { return 2; } int h(void) __attribute__((alias(\"f\")));\n", patched: "f main", elf: true},
		{name: "in a section with others", was: fileF, now: "int x;\n", new: g + "#define O __attribute__((section(\"own\")))\nO int q(void) { return 3; } O int f(void) { return 2; }\n", why: "the section own", elf: true},
		{name: "one static variable less", was: twoN, now: "int x;\n", new: g + "int f(void) { static int n = 1; return ++n; }\n", why: "several static variables"},
		{name: "a constructor", was: "__attribute__((constructor)) int f(void) { return 1; }\n", now: "int x;\n", new: g + "__attribute__((constructor)) int f(void) { return 2; }\n", why: "f ran at startup"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.elf && (runtime.GOOS == "darwin" || strings.Contains(os.Getenv("CC"), "macos")) {
				t.Skip("ELF only")
			}
			p := running(t, map[string]string{"main.c": mainC, "f.c": c.was})
			changes := []Change{{Source: "main.c", New: cfile(t, callsG)}, {Source: "new.c", New: cfile(t, c.new)}}
			if c.now != "" {
				changes = append(changes, Change{Source: "f.c", New: cfile(t, c.now)})
			}
			if c.why != "" {
				refused(t, p, c.why, changes...)
				return
			}
			if l := p.live(t, changes...); symbols(l.Names()) != c.patched || symbols(l.Kept) != c.kept || symbols(l.Joined) != "new.c" {
				t.Errorf("patched %q, kept %q, loaded %q", l.Names(), l.Kept, l.Joined)
			}
		})
	}

	p := running(t, map[string]string{"main.c": mainC, "f.c": weakH})
	if l := p.live(t, Change{Source: "new.c", New: cfile(t, "int h(void) { return 2; }\n")}); len(l.Redirects) > 0 || len(l.Rivals) != 1 || symbols([]string{l.Rivals[0].Name}) != "h" {
		t.Errorf("%+v", l)
	}
	nested := cfile(t, g)
	nested.ExecStack = true
	refused(t, p, "can't run code on its stack", Change{Source: "main.c", New: cfile(t, callsG)}, Change{Source: "new.c", New: nested})
	if hostJump() == 4 {
		return // a jump is as large as the smallest function
	}
	p.Globals[find(p.Globals, "f")].Size, p.Fresh["new.c"] = 2, true
	refused(t, p, "f is too small to redirect", Change{Source: "f.c", New: cfile(t, "int x;\n")}, Change{Source: "new.c", New: cfile(t, "int f(void) { return 2; }\n")})
}

// Between files of the program, in any order of the saves.
func TestMovesInside(t *testing.T) {
	t.Parallel()
	const left, had = "int x;\n", "int h(void) { return 2; }\n"
	now := had + strings.Replace(fileF, "return ++n", "return n += 2", 1)
	for name, saves := range map[string][][2]string{
		"together":          {{"f.c", left}, {"h.c", now}},
		"the old one first": {{"f.c", left}, {}, {"h.c", now}},
		"the new one first": {{"h.c", now}, {}, {"f.c", left}},
	} {
		t.Run(name, func(t *testing.T) {
			p := running(t, map[string]string{"main.c": mainC, "f.c": fileF, "h.c": had})
			n := p.Locals["f.c"][find(p.Locals["f.c"], "n")]
			var changes []Change
			for _, c := range saves {
				if c[0] != "" {
					changes = append(changes, Change{Source: c[0], New: cfile(t, c[1])})
					continue
				}
				if changes[0].Source == "h.c" {
					if re := refused(t, p, "f is in f.c and in h.c", changes...); re != nil && !slices.Equal(re.Also, []string{"f.c"}) {
						t.Error("it isn't tried again")
					}
					continue
				}
				if l := p.live(t, changes...); len(l.Redirects) > 0 || symbols(l.Lost) != "f" {
					t.Errorf("%+v", l)
				}
				changes = nil
			}
			if l := p.live(t, changes...); symbols(l.Names()) != "next" || p.Locals["h.c"][find(p.Locals["h.c"], "n")] != n {
				t.Errorf("patched %q, n was %+v", l.Names(), n)
			}
		})
	}
}

// A static function that another file calls now.
func TestExtern(t *testing.T) {
	const was = "static int g(void) { static int n; return ++n; } int f(void) { return g(); }\n"
	call, g := Change{Source: "main.c", New: cfile(t, callsG)}, Change{Source: "f.c", New: cfile(t, was[len("static "):])}
	for _, order := range [][]Change{{call, g}, {g, call}, {g, {}, call}, {call, {}, g}} {
		p := running(t, map[string]string{"main.c": mainC, "f.c": was})
		k := p.Locals["f.c"][find(p.Locals["f.c"], "g")]
		var changes []Change
		for _, c := range order {
			if c.New != nil {
				changes = append(changes, c)
			} else if changes[0].Source == "main.c" {
				refused(t, p, "the program has no", changes...)
			} else {
				p.live(t, changes...)
				changes = nil
			}
		}
		if l := p.live(t, changes...); !slices.Contains(strings.Fields(symbols(l.Names())), "main") || len(l.Added) > 0 || p.Globals[find(p.Globals, "g")] != k {
			t.Errorf("%+v", l)
		}
	}
}

func TestMoves(t *testing.T) {
	t.Parallel()
	const from, to = "f.c", "new.c"
	var other = strings.Replace(fileF, "return ++n", "return n += 2", 1)
	const left = "static int n = 8; int h(void) { return ++n; }\n"
	for _, c := range []struct {
		name, was, left, now string
		gone, before         bool
		patched, why         string
		kept, own            bool // new.c has the program's n, or one of its own
	}{
		{name: "renamed", was: fileF, gone: true, now: fileF, kept: true},
		{name: "renamed and edited", was: fileF, gone: true, now: other, patched: "next", kept: true},
		{name: "moved", was: fileF, left: "int x;\n", now: other, patched: "next", kept: true},
		{name: "moved, the old file first", was: fileF, left: "int x;\n", now: other, before: true, patched: "next", kept: true},
		{name: "the old file keeps the variable", was: "static int n = 8; int h(void) { return ++n; } int f(void) { return ++n; }\n", left: left, now: "static int n = 5; int f(void) { return n += 2; }\n", patched: "f", own: true},
		{name: "not static anymore", was: fileF, left: "int x;\n", now: strings.Replace(other, "static int n", "int n", 1), patched: "next", kept: true},
		{name: "nobody has it", was: fileF, left: "int x;\n", now: "int y;\n"},
		{name: "a new constructor", was: fileF, gone: true, now: fileF + "__attribute__((constructor)) static void begin(void) {}\n", why: "runs at startup"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := running(t, map[string]string{"main.c": mainC, from: c.was})
			n := p.Locals[from][find(p.Locals[from], "n")]
			var changes []Change
			if c.gone {
				changes = append(changes, Change{Source: from})
			} else {
				changes = append(changes, Change{Source: from, New: cfile(t, c.left)})
			}
			taker := Change{Source: to, New: cfile(t, c.now), Stray: true}
			if c.before {
				if l := p.live(t, changes...); symbols(l.Lost) != "f" {
					t.Errorf("lost %q", l.Lost)
				}
				changes = nil
			}
			changes = append(changes, taker)
			if c.why != "" {
				refused(t, p, c.why, changes...)
				return
			}
			l := p.live(t, changes...)
			if got := symbols(l.Names()); got != c.patched {
				t.Errorf("patched %q, want %q", got, c.patched)
			}
			has := p.Locals[to][find(p.Locals[to], "n")]
			if has == nil {
				has = p.Globals[find(p.Globals, "n")]
			}
			if c.kept && has != n || c.own && (has == nil || has == n) || !c.kept && !c.own && has != nil {
				t.Errorf("n is %+v in the new file and was %+v", has, n)
			}
			if c.kept && (len(l.Moves) != 1 || l.Moves[0] != Move{from, to}) {
				t.Errorf("moves: %v", l.Moves)
			}
		})
	}
}

// A static function with two names goes to another file and comes back.
func TestThereAndBack(t *testing.T) {
	if runtime.GOOS == "darwin" || strings.Contains(os.Getenv("CC"), "macos") {
		t.Skip("ELF only")
	}
	const both = "static int n = 5; static int next(void) { return ++n; } static int again(void) __attribute__((alias(\"next\"))); int f(void) { return again(); }\n"
	f, none := cfile(t, both), cfile(t, "int x;\n")
	p := running(t, map[string]string{"main.c": mainC, "f.c": both})
	n, again, next := p.Locals["f.c"]["n"], p.Locals["f.c"]["again"], p.Locals["f.c"]["next"]
	for _, to := range []string{"new.c", "f.c", "new.c"} {
		from := "f.c"
		if to == from {
			from = "new.c"
		}
		change := Change{Source: from, New: none}
		if from == "new.c" {
			change.New = nil
		}
		if l := p.live(t, change, Change{Source: to, New: f}); len(l.Names()) > 0 {
			t.Errorf("to %s: patched %q", to, l.Names())
		}
		if l := p.Locals[to]; l["n"] != n || l["again"] != again || l["next"] != next || p.Locals[from]["n"] != nil || p.Locals[from]["again"] != nil || p.Locals[from]["next"] != nil {
			t.Errorf("%s has %v, and %s %v", to, l, from, p.Locals[from])
		}
	}
}

// A function that moves unchanged uses what its new file calls by a name.
func TestMovesToOthersOfTheName(t *testing.T) {
	t.Parallel()
	const helper, other = "static int helper(void) { return 21; }\n", "static int helper(void) { return 90; }\n"
	const f, keep = "int f(void) { return helper(); }\n", "int kept(void) { return helper(); }\n"
	const table = "static int (*const table[])(void) = {helper, helper};\n"
	const byTable = "int f(void) { return table[1](); }\n"
	const inside = "int f(void) { int (*const all[])(void) = {helper, helper, helper, helper, helper}; int r = 0; for (int i = 0; i < 5; i++) r += all[i](); return r; }\n"
	const number, count = "static int n = 5;\n", "int f(void) { return ++n; }\n"
	for _, c := range []struct {
		name, a, b      string
		left, now       string
		patched, unlike string // f, and what each file has its own of
		like            string // what the new file has from the old one
	}{
		{"a function", helper + keep + f, other + "int g(void) { return helper(); }\n", helper + keep, other + "int g(void) { return helper(); }\n" + f, "f", "helper", ""},
		{"the same function", helper + keep + f, helper + "int g(void) { return helper(); }\n", helper + keep, helper + "int g(void) { return helper(); }\n" + f, "f", "helper", ""},
		{"a new one", helper + keep + f, "int b;\n", helper + keep, "int b;\n" + other + f, "f", "helper", ""},
		{"a variable", number + "int kept(void) { return n; }\n" + count, "int b;\n", number + "int kept(void) { return n; }\n", "int b;\n" + strings.Replace(number, "5", "6", 1) + count, "f", "n", ""},
		{"in a table", helper + keep + table + byTable, other + "int g(void) { return helper(); }\n", helper + keep, other + "int g(void) { return helper(); }\n" + table + byTable, "f", "helper", ""},
		{"in a constant without a name", helper + keep + inside, other + "int g(void) { return helper(); }\n", helper + keep, other + "int g(void) { return helper(); }\n" + inside, "f", "helper", ""},
		{"one that isn't static", helper + keep + f, "int helper(void) { return 90; }\n", helper + keep, "int helper(void) { return 90; }\n" + f, "f", "helper", ""},
		{"one that was static only here", "int helper(void) { return 21; }\n" + f, other + "int g(void) { return helper(); }\n", "int helper(void) { return 21; }\n", other + "int g(void) { return helper(); }\n" + f, "f", "helper", ""},
		{"all of it", helper + f, "int b;\n", "int a;\n", "int b;\n" + helper + f, "", "", "helper"},
		{"all of it, with a table", helper + table + byTable, "int b;\n", "int a;\n", "int b;\n" + helper + table + byTable, "", "", "helper"},
		{"a global one", "int helper(void) { return 21; }\n" + f, "int b;\n", "int helper(void) { return 21; }\n", "int b; int helper(void);\n" + f, "f", "", ""},
		{"itself", "int f(void) { static int n; return n++ ? n : f(); }\n", "int b;\n", "int a;\n", "int b;\nint f(void) { static int n; return n++ ? n : f(); }\n", "", "", ""},
	} {
		for _, order := range []string{"together", "the old file first"} {
			t.Run(c.name+", "+order, func(t *testing.T) {
				t.Parallel()
				p := running(t, map[string]string{"main.c": mainC, "a.c": c.a, "b.c": c.b})
				p.Lookup = func(name string) (uint64, error) {
					if strings.Contains(name, "mem") || strings.Contains(name, "stack_chk") {
						return 9 << 20, nil
					}
					return 0, nil
				}
				known := func(source, name string) *Known {
					if k := p.Locals[source][find(p.Locals[source], name)]; k != nil {
						return k
					}
					return p.Globals[find(p.Globals, name)]
				}
				unlike, like := known("a.c", c.unlike), known("a.c", c.like)
				changes := []Change{{Source: "a.c", New: cfile(t, c.left)}, {Source: "b.c", New: cfile(t, c.now)}}
				if order != "together" {
					p.live(t, changes[0])
					changes = changes[1:]
				}
				l := p.live(t, changes...)
				if got := symbols(l.Names()); got != c.patched {
					t.Errorf("patched %q, want %q", got, c.patched)
				}
				if now := known("b.c", c.unlike); c.unlike != "" && (now == nil || now == unlike) {
					t.Errorf("%s is %+v in both files", c.unlike, now)
				}
				if now := known("b.c", c.like); now != like {
					t.Errorf("%s is %+v now and was %+v", c.like, now, like)
				}
			})
		}
	}
}

// gcc 15 writes an L in these names, and the program may be from an older one.
func TestNewerNames(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("clang doesn't write it")
	}
	const source = `
static int work(int) __asm__(BEFORE "4workEi");
static int count __asm__(BEFORE "5countE") = 1;
static int work(int x) { return x + ++count; }
int f() { return work(1); }
`
	named := func(before, src string) string { return strings.ReplaceAll(src, "BEFORE", strconv.Quote(before)) }
	const older, newer = "_ZN12_GLOBAL__N_1", "_ZN12_GLOBAL__N_1L"
	eachCompiler(t, func(t *testing.T, cxx string) {
		for _, c := range [][2]string{{older, newer}, {newer, older}, {newer, newer}} {
			p := ownNames(compileWith(t, cxx, named(c[0], source)))
			if l := p.live(t, Change{Source: "a.cpp", New: compileWith(t, cxx, named(c[1], source))}); len(l.Names()) > 0 {
				t.Errorf("%s: patched %q", c, l.Names())
			}
			edited := strings.Replace(source, "return x +", "return 2 + x +", 1)
			l := p.live(t, Change{Source: "a.cpp", New: compileWith(t, cxx, named(c[1], edited))})
			if symbols(l.Names()) != "ZN12_GLOBAL__N_14workEi" || len(l.Fresh) > 0 {
				t.Errorf("%s: patched %q, new %q", c, l.Names(), l.Fresh)
			}
		}
	})
}
