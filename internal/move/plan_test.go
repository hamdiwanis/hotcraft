package move

import (
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const source = `
extern int rest(int);
extern int wide(int *, long);
extern void *memset(void *, int, unsigned long);
struct pair { int a; long b; };
int calls;
int run(int seed) {
	int total = seed;
	int list[4] = {1, 2, 3, 4};
	struct pair p = {1, 2};
	char text[24] = "text";
	while (rest(total)) {
		total += 2;
		list[total & 3] = total;
		p.b += wide(list, p.a);
		calls++;
		for (int i = 0; i < 3; i++) {
			total += list[i];
		}
	}
	return total + text[0];
}
`

const tryBlock = `		Guard guard(&total);
		try {
			total += Text("x").size();
			if (total > 10) throw total;
		} catch (int n) {
			total += n;
		}
`

const withObjects = `
extern "C" int rest(int);
extern "C" void ring(const char *);
struct Guard {
	int *p;
	Guard(int *p);
	~Guard();
};
struct Text { char *p; Text(const char *); ~Text(); int size() const; };
struct Pair { Text a; Pair(Text t) : a(t) {} };
Text twice(const Text &);
extern "C" int run(int seed) {
	int total = seed;
	Text name("name");
	while (rest(total)) {
		total += 2;
` + tryBlock + `		const Text &held = Text("held");
		ring(held.p);
	}
	return total + name.size();
}
`

// compiler compiles one function in the formats that hotcraft reads.
type compiler struct {
	t    *testing.T
	name string // the symbol
	args []string
}

func compilers(t *testing.T) map[string]compiler {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	host := []string{cc, "-ffunction-sections"}
	if b, _ := exec.Command(cc, "--version").Output(); !strings.Contains(string(b), "clang") {
		host = append(host, "-fmerge-constants") // as hcc compiles with gcc
	}
	out := map[string]compiler{"host": {t, "run", host}}
	if runtime.GOOS == "darwin" {
		out["host"] = compiler{t, "_run", host}
	} else if clang, err := exec.LookPath("clang"); err == nil {
		out["macOS"] = compiler{t, "_run", []string{clang, "-target", "arm64-apple-macos11"}}
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		out["AVX"] = compiler{t, "run", append(slices.Clone(host), "-march=x86-64-v3")}
	}
	return out
}

func onHost(t *testing.T, test func(*testing.T, compiler)) {
	for format, cc := range compilers(t) {
		if format != "macOS" {
			t.Run(format, func(t *testing.T) {
				cc.t = t
				test(t, cc)
			})
		}
	}
}

// unguarded compiles without a Mac's check of frames with arrays, which moves
// the variables.
func (c compiler) unguarded() compiler {
	if strings.HasPrefix(c.name, "_") {
		c.args = append(slices.Clone(c.args), "-fno-stack-protector")
	}
	return c
}

func (c compiler) object(args ...string) (*Func, error) {
	c.t.Helper()
	return FromObject(c.file(args...))
}

func (c compiler) run(args ...string) {
	c.t.Helper()
	if out, err := exec.Command(c.args[0], slices.Concat(c.args[1:], []string{"-w", "-g", "-O0"}, args)...).CombinedOutput(); err != nil {
		c.t.Fatalf("%v\n%s", err, out)
	}
}

func (c compiler) file(args ...string) (*obj.File, *obj.Atom) {
	c.t.Helper()
	o := filepath.Join(c.t.TempDir(), "x.o")
	cmd := exec.Command(c.args[0], slices.Concat(c.args[1:], []string{"-w", "-g", "-O0", "-o", o}, args)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		c.t.Fatalf("%v\n%s", err, out)
	}
	f, err := obj.OpenDebug(o)
	if err != nil {
		c.t.Fatal(err)
	}
	return f, f.Defs[c.name].Atom
}

func (c compiler) compile(text string, args ...string) (*Func, error) {
	c.t.Helper()
	return c.object(append(args, "-c", c.source(text))...)
}

func (c compiler) program(text string, args ...string) (*Func, error) {
	c.t.Helper()
	_, fn, err := c.built(text, args...)
	return fn, err
}

func (c compiler) built(text string, args ...string) (string, *Func, error) {
	c.t.Helper()
	p := filepath.Join(c.t.TempDir(), "x")
	if strings.HasPrefix(c.name, "_") { // a Mac's programs leave the debug information in the object files
		o := p + ".o"
		link := func(l string) bool { return strings.HasPrefix(l, "-l") }
		c.run(append(slices.DeleteFunc(slices.Clone(args), link), "-c", c.source(text), "-o", o)...)
		c.run(append(args, o, "-o", p)...)
		f, err := obj.OpenDebug(o)
		if err != nil {
			c.t.Fatal(err)
		}
		fn, err := FromObject(f, f.Defs[c.name].Atom)
		return p, fn, err
	}
	if out, err := exec.Command(c.args[0], slices.Concat(c.args[1:], []string{"-w", "-g", "-O0", "-o", p, c.source(text)}, args)...).CombinedOutput(); err != nil {
		c.t.Fatalf("%v\n%s", err, out)
	}
	e, err := elf.Open(p)
	if err != nil {
		c.t.Fatal(err)
	}
	defer e.Close()
	syms, err := e.Symbols()
	if err != nil {
		c.t.Fatal(err)
	}
	s := syms[slices.IndexFunc(syms, func(s elf.Symbol) bool { return s.Name == c.name })]
	fn, err := FromProgram(p, c.name, s.Value, s.Size)
	return p, fn, err
}

// loose compiles for Arrange.
func (c compiler) loose(text string, like *Func) (*Func, error) {
	c.t.Helper()
	return FromObject(c.looseFile(text, like))
}

func (c compiler) looseFile(text string, like *Func) (*obj.File, *obj.Atom) {
	c.t.Helper()
	s := c.write("x.s", "")
	args := append(like.LooseOptions(), "-S", "-w", "-g", "-O0", "-o", s, c.source(text))
	if out, err := exec.Command(c.args[0], slices.Concat(c.args[1:], args)...).CombinedOutput(); err != nil {
		c.t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(s)
	if err != nil {
		c.t.Fatal(err)
	}
	return c.file("-c", c.write("y.s", Loosen(string(b), c.name)))
}

func (c compiler) library() string {
	if strings.HasPrefix(c.name, "_") {
		return "-lc++"
	}
	return "-lstdc++"
}

func (c compiler) source(text string) string {
	if strings.Contains(text, `extern "C"`) {
		return c.write("x.cpp", text)
	}
	return c.write("x.c", text)
}

func (c compiler) write(name, text string) string {
	c.t.Helper()
	p := filepath.Join(c.t.TempDir(), name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		c.t.Fatal(err)
	}
	return p
}

// lines returns where the jumps of a plan lead to in the source.
func (p *Plan) lines(run *Func) (from, to []int) {
	for _, j := range p.Jumps {
		from = append(from, run.rows[run.rowAt(j.At)].line)
		to = append(to, p.Target.rows[p.Target.rowAt(j.To)].line)
	}
	return from, to
}

func TestPlan(t *testing.T) {
	const setjmp = "\textern int setjmp(void *) __attribute__((returns_twice));\n\tstatic long env[64];\n\tif (setjmp(env)) return 1;\n"
	mode := []string{"int calls;", "int calls;\nenum mode { IDLE, BUSY };", "\tint total = seed;\n", "\tint total = seed;\n\tenum mode mode = seed;\n\trest(mode);\n"}
	for _, c := range []struct {
		name  string
		cpp   bool
		first []string // edits of the source before the call began
		edit  []string
		line  int    // of the jump in the new version, or 0
		why   string // it can't move
	}{
		{name: "nothing", line: 13},
		{name: "constant", edit: []string{"total += 2", "total += 3"}, line: 13},
		{name: "condition", edit: []string{"rest(total)", "rest(total) && total"}, line: 13},
		{name: "call", edit: []string{"wide(list, p.a)", "wide(list, 7) + rest(1)"}, line: 13},
		{name: "added", edit: []string{"\t\tcalls++;\n", "\t\tcalls++;\n\t\ttext[1] = 'x';\n"}, line: 13},
		{name: "removed", edit: []string{"\t\tlist[total & 3] = total;\n", ""}, line: 13},
		{name: "added at the start", first: []string{"while (rest(total)) {", "for (;;) {"}, edit: []string{"\t\ttotal += 2;\n", "\t\tcalls += total;\n\t\ttotal += 2;\n"}, line: 13},
		{name: "added at the start of a count", first: []string{"while (rest(total)) {", "for (int n = 1;; n++) {"}, edit: []string{"\t\ttotal += 2;\n", "\t\tcalls += n;\n\t\ttotal += 2;\n"}, line: 13},
		{name: "added at the start before a lambda", cpp: true, first: []string{"while (rest(total)) {\n\t\ttotal += 2;", "for (;;) {\n\t\ttotal += [] { return 1; }();"},
			edit: []string{"\t\ttotal += []", "\t\ttotal += [](int n) { return n * 1000; }(total > 0);\n\t\ttotal += []"}, line: 16},
		{name: "lines before", edit: []string{"int calls;", "\n\nint calls;"}, line: 15},
		{name: "after the loop", edit: []string{"text[0]", "text[1]"}, line: 13},
		{name: "before", edit: []string{"= {1, 2};", "= {1, 3};"}, why: "line 10 changed, and its loop doesn't come back there"},
		{name: "after a loop that ended", first: []string{"\tint total = seed;\n", "\tint total = seed;\n\tfor (int i = 0; i < 3; i++) total++;\n"},
			edit: []string{"total++;\n", "total--;\n"}, why: "line 9 changed, and its loop doesn't come back there"},
		{name: "type", edit: []string{"int total = seed", "unsigned total = seed"}, why: "the type of total changed"},
		{name: "struct", edit: []string{"int a; long b;", "long a; long b;"}, why: "changed"},
		{name: "enum", first: mode, edit: []string{"IDLE, BUSY", "IDLE, WARM, BUSY"}, why: "the type of mode changed"},
		{name: "enum grown", first: mode, edit: []string{"IDLE, BUSY", "IDLE, BUSY, DONE", "total += 2", "total += DONE"}, line: 16},
		{name: "swapped", edit: []string{"struct pair p = {1, 2};\n\tchar text[24] = \"text\";", "char text[24] = \"text\";\n\tstruct pair p = {1, 2};"}, why: "changed"},
		{name: "alloca", first: []string{"\t\tcalls++;\n", "\t\tchar room[total];\n\t\trest(room[0]);\n"}, edit: []string{"total += 2", "total += 3"}, why: "alloca"},
		{name: "large alignment", first: []string{"\t\tcalls++;\n", "\t\tint wide[8] __attribute__((aligned(32))) = {total};\n\t\trest(wide[1]);\n"}, edit: []string{"total += 2", "total += 3"}, why: "a large alignment"},
		{name: "setjmp", first: []string{"\t\tcalls++;\n", setjmp}, edit: []string{"total += 2", "total += 3"}, why: "setjmp"},
		{name: "setjmp removed", first: []string{"\t\tcalls++;\n", setjmp}, edit: []string{setjmp, ""}, why: "setjmp"},
		{name: "goto", edit: []string{"\t\tcalls++;\n", "\t\tstatic void *to[] = {&&one, &&two};\n\t\tgoto *to[total & 1];\n\tone:\n\t\tcalls++;\n\ttwo:\n"}, why: "goto"},
		{name: "exceptions", cpp: true, edit: []string{"total += n", "total += n + 1"}, line: 15},
		{name: "object added", cpp: true, edit: []string{"\t\tring(held.p);\n", "\t\tring(held.p);\n\t\tText more(\"more\");\n\t\tring(more.p);\n"}, line: 15},
		{name: "object removed", cpp: true, edit: []string{"\t\tGuard guard(&total);\n", ""}, line: 15},
		{name: "handlers in another order", cpp: true, first: []string{"\tText name(\"name\");\n", "\tPair pair(\"pair\");\n\tText name(\"name\");\n",
			"\t\tconst Text &held = Text(\"held\");\n\t\tring(held.p);\n", "\t\tring(twice(pair.a).p);\n\t\tfor (int i = 0; i < 2; i++) {\n\t\t\ttotal++;\n\t\t}\n", tryBlock, ""},
			edit: []string{"\t\tring(twice", "\t\tif (total % 2) {\n\t\t\ttotal--;\n\t\t}\n\t\tring(twice"}, line: 16},
		{name: "object before", cpp: true, edit: []string{"Text name(\"name\")", "Text name(\"other\"), two(\"two\")"}, why: "changed, and its loop doesn't come back there"},
		{name: "no loop", first: []string{"while (rest(total)) {", "if (rest(total)) {", "for (int i = 0; i < 3; i++) {", "{ int i = 1;"}, edit: []string{"total += 2", "total += 3"}, why: "it has no loop"},
	} {
		for format, cc := range compilers(t) {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				cc.t = t
				text := source
				if c.cpp {
					text = withObjects
				}
				was := change(t, text, c.first)
				is := change(t, was, c.edit)
				p, old, err := cc.plan(was, is)
				if c.why != "" {
					if err == nil {
						err = p.Why // of the loop that the edit is in the way of
					}
					why := c.why
					if c.name == "large alignment" && old != nil && old.gnu { // it has the address in x19, and the frame keeps its size
						why = "a register has a value there"
					}
					if err == nil || !strings.Contains(err.Error(), why) {
						t.Errorf("error %v, want %q", err, why)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if _, to := p.lines(old); !slices.Contains(to, c.line) && !slices.Contains(to, c.line-1) {
					t.Errorf("goes on at lines %v, want %d", to, c.line)
				}
			})
		}
	}
}

// A call may stay in a loop that has no jump, or be past the last one that has.
// The step of the loop is shorter than a jump, and the function ends after it.
func TestPlanAtTheEnd(t *testing.T) { onHost(t, testPlanAtTheEnd) }

func testPlanAtTheEnd(t *testing.T, cc compiler) {
	const text = "extern \"C\" int rest(int);\nextern \"C\" int wide(void *, long);\nextern \"C\" int run() {\n\tstruct { int x, y; } p = {3, 4};\n\tfor (int n = 1;; n++) {\n\t\twide(&p, n);\n\t\trest(20000);\n\t}\n}\n"
	old, err := cc.compile(text)
	if err != nil {
		t.Fatal(err)
	}
	next, err := cc.compile(change(t, text, []string{"rest(20000);", "rest(20000);\n\t\tlong more[2] = {n, 1};\n\t\tp.x = more[1];"}))
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEdit(old, old, next)
	if err != nil {
		t.Fatal(err)
	}
	for r := range e.rows {
		if j, err := e.at(old, r, r); err == nil && j.At+e.jump > len(old.Code) {
			t.Errorf("a jump at %d in %d bytes", j.At, len(old.Code))
		}
	}
}

// A statement that is new before a loop, and begins like it, must not run in the
// middle of that loop.
func TestPlanSameStart(t *testing.T) {
	const loop = "for (;;) {\n\t\tcalls = n;\n\t\tif (rest(1)) break;\n\t}\n"
	const text = "extern int rest(int);\nint calls, last;\nint run(int n) {\n\t"
	inner := text + "for (;;) {\n\trest(9);\n\t" + loop + "\t}\n}\n"
	for format, cc := range compilers(t) {
		cc.t = t
		p, old, err := cc.plan(text+loop+"}\n", text+"last = n;\n\t"+loop+"}\n")
		if err == nil || !strings.Contains(err.Error(), "its loop doesn't come back there") {
			t.Errorf("%s: plan %v, error %v", format, p, err)
		}
		if p, old, err = cc.plan(inner, strings.Replace(inner, "rest(9);\n", "rest(9);\n\tlast = n;\n", 1)); err != nil {
			t.Fatal(err)
		}
		if from, to := p.lines(old); slices.Contains(from, 7) || slices.Contains(to, 6) {
			t.Errorf("%s: from lines %v to %v", format, from, to)
		}
	}
}

// The code before the loop looks the same, but uses another variable that has
// the same name or none.
func TestPlanOther(t *testing.T) {
	const text = `
extern int rest(int);
static inline __attribute__((always_inline)) int less(int a, int b) { return a - b; }
int run(int seed) {
	int kept = less(seed + 9, seed);
	int x = seed + 10;
	{ int x = seed + 20; x++; kept += x; }
	{ int only = seed + 30; kept += only; }
	for (;;) {
		if (rest(kept)) break;
	}
	return kept;
}
`
	for _, c := range []struct {
		name string
		edit []string
		line int // that is in the way, or 0
	}{
		{"nothing before", []string{"rest(kept)", "rest(kept + 1)"}, 0},
		{"inlined", []string{"return a - b", "return b - a"}, 3},
		{"outer", []string{"x++; kept += x; }", "x++; } kept += x;"}, 7},
		{"outlives its block", []string{"{ int only = seed + 30; kept += only; }", "int only = seed + 30; kept += only;", "rest(kept)", "rest(kept + only)"}, 8},
	} {
		for format, cc := range compilers(t) {
			t.Run(c.name+"/"+format, func(t *testing.T) {
				cc.t = t
				p, _, err := cc.plan(text, change(t, text, c.edit))
				if c.line == 0 && err != nil {
					t.Fatal(err)
				} else if want := fmt.Sprintf("line %d changed, and its loop doesn't come back there", c.line); c.line > 0 && (err == nil || err.Error() != want) {
					t.Errorf("plan %v, error %v, want %q", p, err, want)
				}
			})
		}
	}
}

// New objects whose code to destroy them comes after the loop.
func TestArrangeObjects(t *testing.T) { onHost(t, testArrangeObjects) }

func testArrangeObjects(t *testing.T, cc compiler) {
	cc = cc.unguarded()
	const text = `
struct Text {
	long size, room[5];
	Text(long);
	Text(const Text &);
	~Text();
	long length() const;
};
extern "C" int rest(long);
extern "C" long run(long seed) {
	long kept = seed;
	for (;;) {
		kept++;
		if (rest(kept)) break;
		kept--;
	}
	return kept;
}
`
	for _, now := range []string{
		"Text s = Text(kept); kept = s.length();",
		"Text s(Text(3)); kept = s.length();",
		"kept = (kept & 1 ? Text(kept).length() : 3);",
		"{ Text a(1); rest(a.length()); } { long b[6] = {kept}; rest(b[1]); } Text c(kept); kept = c.length();",
	} {
		is := change(t, text, []string{"kept--;", now})
		_, old, err := cc.plan(text, is)
		if err != nil {
			t.Errorf("%s: %v", now, err)
			continue
		}
		if !old.Loose() {
			continue
		}
		base, err := cc.loose(is, old)
		if err != nil {
			t.Fatal(err)
		}
		for i, v := range base.vars {
			for _, w := range base.vars[i+1:] {
				if v.off < w.off+w.typ.Size && w.off < v.off+v.typ.Size {
					t.Errorf("%s: %s and %s are in the same place", now, v.name, w.name)
				}
			}
		}
	}
}

// gcc shares places there although LooseOptions says no.
func TestOptimisedByAttribute(t *testing.T) {
	const text = `
extern int rest(void *);
__attribute__((optimize("O1", "no-omit-frame-pointer"))) int run(int seed) {
	int kept = seed;
	rest(&seed);
	for (;;) {
		kept++;
		if (rest(&kept)) break;
		rest(&seed);
	}
	return kept;
}
`
	for format, cc := range compilers(t) {
		cc.t = t
		f, err := cc.compile(text)
		if err == nil && f.gcc || err != nil && err.Error() != "it is built with optimisation" { // clang has no such attribute
			t.Errorf("%s: %v", format, err)
		}
	}
}

func TestReaches(t *testing.T) {
	was := change(t, source, []string{"\treturn total", "\trest(100);\n\treturn total"})
	for _, c := range []struct {
		edit      []string
		line      int
		can, sure bool
	}{
		{[]string{"total += list[i]", "total += list[i] + 1"}, 16, true, true},
		{[]string{"total += list[i]", "total += list[i] + 1"}, 22, false, false},
		{[]string{"total += 2", "total += 3"}, 14, true, false}, // through the inner loop
	} {
		for format, cc := range compilers(t) {
			cc.t = t
			old, err := cc.compile(was)
			if err != nil {
				t.Fatal(err)
			}
			new, err := cc.compile(change(t, was, c.edit))
			if err != nil {
				t.Fatal(err)
			}
			e, err := NewEdit(old, old, new)
			if err != nil {
				t.Fatal(err)
			}
			p, err := e.Direct(new)
			if err != nil {
				t.Fatal(err)
			}
			at := old.rows[slices.IndexFunc(old.rows, func(r row) bool { return r.line == c.line })].off
			if can, sure := e.Reaches(p, at); can != c.can || sure != c.sure {
				t.Errorf("%s, line %d: %v and %v", format, c.line, can, sure)
			}
		}
	}
}

func TestPrefixes(t *testing.T) {
	for _, c := range []struct {
		sizes   []int
		block   int // begins with this instruction
		lines   map[int]string
		entered []int // where older code gets into this one
		want    int
	}{
		{[]int{3, 4, 3}, 0, nil, nil, 0},
		{[]int{4, 3, 3}, 0, nil, nil, 1},
		{[]int{4, 1, 3}, 0, nil, nil, 2},
		{[]int{4, 1, 3}, 2, nil, nil, 0}, // something leads there
		{[]int{4, 1, 1, 3}, 0, nil, nil, 0},
		{[]int{4, 1, 1, 3}, 0, map[int]string{4: "a.c:1"}, nil, 1},
		{[]int{4, 1, 1, 3}, 0, map[int]string{4: "a.c:1", 5: "a.c:2", 6: "a.c:3"}, nil, 0},
		{[]int{1, 1, 1, 1, 1, 7}, 0, nil, nil, 2},
		{[]int{4, 1}, 0, nil, nil, 0},
		{[]int{4, 1, 3}, 0, nil, []int{0}, 2},
		{[]int{4, 1, 3}, 0, nil, []int{5}, 0},
	} {
		f := &Func{blocks: []block{{}, {from: c.block}}, lines: c.lines}
		for i, n := range c.sizes {
			f.ins = append(f.ins, ins{off: len(f.Code), n: n})
			f.Code = append(f.Code, make([]byte, n)...)
			f.of = append(f.of, 0)
			if c.block > 0 && i >= c.block {
				f.of[i] = 1
			}
		}
		if got := (&Edit{run: f, Entered: c.entered}).prefixes(0, 5); got != c.want {
			t.Errorf("%+v: %d", c, got)
		}
	}
}

// Where the threads can't be looked at, the jump goes to a longer instruction.
func TestWhole(t *testing.T) {
	was := change(t, source, []string{"rest(total)", "total < 5"})
	is := change(t, was, []string{"calls++", "calls--"})
	for format, cc := range compilers(t) {
		cc.t = t
		old, err := cc.compile(was)
		if err != nil {
			t.Fatal(err)
		}
		new, err := cc.compile(is)
		if err != nil {
			t.Fatal(err)
		}
		e, err := NewEdit(old, old, new)
		if err != nil {
			t.Fatal(err)
		}
		for _, e.Whole = range []bool{false, true} {
			p, err := e.Direct(new)
			if err != nil {
				t.Fatal(err)
			}
			if whole := !slices.ContainsFunc(p.Jumps, func(j Jump) bool { return !j.Whole }); whole != (e.Whole || new.arm) {
				t.Errorf("%s: %+v", format, p.Jumps)
			}
		}
	}
}

func (c compiler) plan(was, is string) (p *Plan, old *Func, err error) {
	c.t.Helper()
	if old, err = c.compile(was); err != nil {
		return nil, nil, err
	}
	new, err := c.compile(is)
	if err != nil {
		return nil, nil, err
	}
	e, err := NewEdit(old, old, new)
	if err != nil {
		return nil, nil, err
	}
	if p, err = e.Direct(new); errors.Is(err, ErrMoved) && new.Loose() {
		base, err := c.loose(is, new)
		if err != nil {
			return nil, nil, err
		}
		p, err = e.Arrange(base)
		return p, old, err
	}
	return p, old, err
}

func change(t *testing.T, text string, pairs []string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(text, pairs[i]) != 1 {
			t.Fatalf("%q is there %d times", pairs[i], strings.Count(text, pairs[i]))
		}
		text = strings.Replace(text, pairs[i], pairs[i+1], 1)
	}
	return text
}

// The program may have a table for a switch, which its patches don't have.
// Only the program's debug information is there.
func TestSwitch(t *testing.T) {
	for format, cc := range compilers(t) {
		t.Run(format, func(t *testing.T) {
			cc.t = t
			program := format != "macOS" && runtime.GOOS == "linux"
			var cases strings.Builder
			few := 6
			if program && runtime.GOARCH == "arm64" { // fewer get no table there
				few = 16
			}
			for i := range few {
				fmt.Fprintf(&cases, "\t\tcase %d: total += rest(%d); break;\n", i, i)
			}
			was := change(t, source, []string{"\t\tcalls++;\n", "\t\tswitch (calls++) {\n" + cases.String() + "\t\t}\n"})
			is := change(t, was, []string{"total += 2", "total += 3"})
			must := func(f *Func, err error) *Func {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				return f
			}
			run := must(cc.compile(was))
			if program {
				run = must(cc.program(was+"int rest(int n) { return n; }\nint wide(int *p, long n) { return *p; }\nint main() { return run(1); }\n", "-fjump-tables")) // which gcc 15 only does if asked
				if !slices.ContainsFunc(run.ins, func(n ins) bool { return n.flow == computed }) || run.wild {
					t.Error("no table was found")
				}
			}
			old := must(cc.compile(was, "-fno-jump-tables"))
			old.vars = nil
			e, err := NewEdit(run, old, must(cc.compile(is, "-fno-jump-tables")))
			if err != nil {
				t.Fatal(err)
			}
			if p, err := e.Direct(e.new); err != nil || len(p.Jumps) == 0 {
				t.Errorf("plan %v, error %v", p, err)
			}
			if e, err = NewEdit(e.new, e.new, must(cc.compile(was, "-fno-jump-tables"))); err != nil {
				t.Fatal(err)
			}
			if p, err := e.Direct(run); err != nil || len(p.Jumps) == 0 || p.Target != run {
				t.Errorf("back again: plan %v, error %v", p, err)
			}
		})
	}
}

// With gcc, a new variable takes the place of others. The running call keeps
// its places, and the new version is arranged around them.
func TestArrange(t *testing.T) { onHost(t, testArrange) }

func testArrange(t *testing.T, cc compiler) {
	must := func(f *Func, err error) *Func {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	old := must(cc.compile(source))
	if !old.Loose() {
		t.Skip("only for x86-64")
	}
	text := change(t, source, []string{"\t\tcalls++;\n", "\t\tint extra[3] = {total, 2, 3};\n\t\twide(extra, extra[total & 1]);\n"})
	new := must(cc.compile(text))
	run, was := old, old
	low := old.lowest()
	for n := 2; n < 5; n++ { // one edit after the other
		e, err := NewEdit(run, was, new)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Direct(new); n == 2 && old.gcc && !errors.Is(err, ErrMoved) {
			t.Fatalf("error %v", err)
		}
		p, err := e.Arrange(must(cc.loose(text, new)))
		if err != nil {
			t.Fatal(err)
		}
		places := map[string]int64{}
		for _, v := range old.vars {
			places[v.name] = v.off
		}
		for _, v := range p.Target.vars {
			if off, ok := places[v.name]; ok && v.off != off && v.name != "i" {
				t.Errorf("%s went from %d to %d", v.name, off, v.off)
			} else if v.name == "extra" && v.off+v.typ.Size > low {
				t.Errorf("extra is at %d, in the old frame, which ends at %d", v.off, low)
			}
		}
		if d := p.Deeper; d.More < 0 || n == 2 && d.More < 12 || d.Extra <= 0 {
			t.Errorf("edit %d makes the frame deeper by %+v", n, d)
		}
		back := run.saved
		if run.arm { // the new code gives back x29 and x30 itself
			back = slices.DeleteFunc(slices.Clone(back), func(s saved) bool { return s.reg == x29 || s.reg == x30 })
		}
		if len(p.Back) != len(back) {
			t.Errorf("edit %d gives back %v of %v", n, p.Back, back)
		}
		run, was = p.Target, new
		text = change(t, text, []string{fmt.Sprintf("total += %d", n), fmt.Sprintf("total += %d", n+1)})
		new = must(cc.compile(text))
	}
}

// The caller has values in registers, and the compile for Arrange doesn't save
// those that assembly code changes.
func TestArrangeRegisters(t *testing.T) { onHost(t, testArrangeRegisters) }

func testArrangeRegisters(t *testing.T, cc compiler) {
	old, err := cc.compile(source)
	if err != nil {
		t.Fatal(err)
	}
	if !old.Loose() {
		t.Skip("only for x86-64")
	}
	type test struct{ code, why string }
	tests, reg := []test{
		{`"mov %0, %%r12; mov %%r12, %0" : "+r"(more[1])`, "changes a register"},
		{`"vaddps %%zmm1, %%zmm2, %%zmm3" :`, "doesn't know"},
	}, "r12"
	if old.arm {
		tests, reg = []test{
			{`"mov x20, %0; mov %0, x20" : "+r"(more[1])`, "changes a register"},
			{`"fmov d9, %0; fmov %0, d9" : "+r"(more[1])`, "changes a register"},
			{`".inst 0x04a20020" :`, "doesn't know"}, // add z0.s, z1.s, z2.s
		}, "x20"
	}
	for _, c := range tests {
		is := change(t, source, []string{"\t\tcalls++;\n", "\t\tlong more[4] = {total};\n\t\t__asm__ volatile(" + c.code + ` : : "` + reg + `");` + "\n"})
		p, _, err := cc.plan(source, is)
		if err == nil || old.gcc && !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: plan %v, error %v", c.code, p, err)
		}
	}
}

// The new variable ends where one starts that is only used before the loop.
func TestArrangeStart(t *testing.T) { onHost(t, testArrangeStart) }

func testArrangeStart(t *testing.T, cc compiler) {
	was := `
extern int rest(int);
extern void fill(long *);
int run(int seed) {
	int total = seed;
	long early[7];
	fill(early);
	while (rest(total)) {
		total++;
	}
	return total;
}
`
	is := change(t, was, []string{"\t\ttotal++;\n", "\t\tlong more[4];\n\t\tfill(more);\n\t\ttotal += more[1];\n"})
	p, old, err := cc.unguarded().plan(was, is)
	if err != nil {
		t.Fatal(err)
	}
	if _, to := p.lines(old); !slices.Contains(to, 8) {
		t.Errorf("goes on at lines %v, want 8", to)
	}
}

// Debuggers have to find the variables in the arranged frame, or say that they
// can't.
func TestCorrect(t *testing.T) { onHost(t, testCorrect) }

func testCorrect(t *testing.T, cc compiler) {
	must := func(f *Func, err error) *Func {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	old := must(cc.compile(source))
	if !old.Loose() {
		t.Skip("only for x86-64")
	}
	text := change(t, source, []string{"\t\tcalls++;\n", "\t\tint extra[30] = {total, 2, 3};\n\t\twide(extra, extra[total & 1]);\n"})
	new := must(cc.compile(text))
	e, err := NewEdit(old, old, new)
	if err != nil {
		t.Fatal(err)
	}
	file, atom := cc.looseFile(text, new)
	base := must(FromObject(file, atom))
	p, err := e.Arrange(base)
	if err != nil {
		t.Fatal(err)
	}
	d, err := file.Debug()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Target.Correct(d, atom.Addr); err != nil {
		t.Fatal(err)
	}
	says := &Func{Name: base.Name, Code: p.Target.Code, refs: base.refs, pads: base.pads, arm: base.arm}
	if err := says.describe(d, atom.Addr); err != nil {
		t.Fatal(err)
	}
	moved, lost := 0, 0
	for i, v := range says.vars {
		is := p.Target.vars[i]
		if v.loc[0] == breg7 && !base.arm {
			v.off += p.Target.body - says.body
		}
		switch {
		case v.name != is.name:
			t.Fatalf("%s instead of %s", v.name, is.name)
		case v.lost:
			lost++
		case v.off != is.off:
			t.Errorf("%s is at %d, and debuggers look at %d", v.name, is.off, v.off)
		case v.off != base.vars[i].off:
			moved++
		}
	}
	t.Logf("%d of %d moved, %d can't be shown", moved, len(says.vars), lost)
	if moved == 0 || len(says.vars) != len(base.vars) {
		t.Error("nothing was corrected")
	}
}

func TestAVX512(t *testing.T) {
	cc, ok := compilers(t)["AVX"]
	if !ok {
		t.Skip("only for x86-64")
	}
	cc.args = append(cc.args, "-march=x86-64-v4")
	testCorrect(t, cc)
	testManyArguments(t, cc)
}

func TestCorrectInlined(t *testing.T) { onHost(t, testCorrectInlined) }

func testCorrectInlined(t *testing.T, cc compiler) {
	text := "static inline __attribute__((always_inline)) int twice(int n) { int two = n * 2; return two; }\n" + strings.Replace(source, "total += 2;", "total += twice(1);", 1)
	file, atom := cc.file("-c", cc.source(text))
	f, err := FromObject(file, atom)
	if err != nil {
		t.Fatal(err)
	}
	d, err := file.Debug()
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Correct(d, atom.Addr); !errors.Is(err, errPlace) {
		t.Errorf("error %v", err)
	}
}

// The next edit begins with what was borrowed: a variable that seems to have
// no value at the loop's condition would lose it.
func TestBorrow(t *testing.T) { onHost(t, testBorrow) }

func testBorrow(t *testing.T, cc compiler) {
	const text = `
extern int rest(int);
extern int wide(int *, long);
static inline __attribute__((always_inline)) int twice(int n) { int two = n * 2; return two; }
int main(void) {
	int total = 0;
	for (int i = 1; i < 1000; i++) {
		total += twice(i);
		rest(total);
	}
}
`
	cc = cc.unguarded()
	cc.name = strings.Replace(cc.name, "run", "main", 1)
	must := func(f *Func, err error) *Func {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	run, old, same := must(cc.compile(text)), must(cc.compile(text)), must(cc.compile(text))
	old.vars, old.inlined = nil, nil
	if _, err := NewEdit(run, old, same); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(old.inlined, run.inlined) || len(run.inlined) == 0 {
		t.Errorf("inlined code at %v, want %v", old.inlined, run.inlined)
	}
	for i, v := range run.vars {
		if w := old.vars[i]; w.name != v.name || w.off != v.off || !slices.Equal(w.scope, v.scope) {
			t.Errorf("%s at %d in %v, want %s at %d in %v", w.name, w.off, w.scope, v.name, v.off, v.scope)
		}
	}

	size := 40
	if !old.Loose() {
		size = 1 // in a larger frame, clang gets to the variables in another way
	}
	new := change(t, text, []string{"\t\trest(total);\n", fmt.Sprintf("\t\tint extra[%d]", size) + " = {total, 2, 3};\n\t\twide(extra, total);\n"})
	next := must(cc.compile(new))
	e, err := NewEdit(old, old, next)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.Direct(next)
	if errors.Is(err, ErrMoved) && old.Loose() {
		p, err = e.Arrange(must(cc.loose(new, next)))
	}
	if errors.Is(err, ErrMoved) {
		return
	}
	if err != nil || len(p.Jumps) == 0 {
		t.Fatalf("plan %v, error %v", p, err)
	}
	for _, name := range []string{"total", "i"} {
		at := func(f *Func) int64 {
			return f.vars[slices.IndexFunc(f.vars, func(v *variable) bool { return v.name == name })].off
		}
		if at(p.Target) != at(run) {
			t.Errorf("%s is at %d, but the new code looks for it at %d", name, at(run), at(p.Target))
		}
	}
}

// With AVX, gcc saves r10 in a function like this one, and has its variables in
// other places.
func TestManyArguments(t *testing.T) { onHost(t, testManyArguments) }

func testManyArguments(t *testing.T, cc compiler) {
	const text = `
extern int rest(int, int, int, int, int, int, long, double);
extern int wide(int *, long);
int run(void) {
	int total = 0;
	long last[4] = {0};
	float at = 1;
	while (rest(1, 2, 3, 4, 5, total, last[0] + last[1], at)) {
		total += 2;
		at += 1.5f;
		last[total & 3] = total;
	}
	return total;
}
`
	must := func(f *Func, err error) *Func {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	new := change(t, text, []string{"\t\ttotal += 2;\n", "\t\tint more[40] = {total};\n\t\ttotal += wide(more, 3);\n"})
	old, next := must(cc.compile(text)), must(cc.compile(new))
	if !old.gcc {
		t.Skip("only for gcc")
	}
	e, err := NewEdit(old, old, next)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.Arrange(must(cc.loose(new, next)))
	if err != nil || len(p.Jumps) == 0 {
		t.Fatalf("plan %v, error %v", p, err)
	}
	if slices.ContainsFunc(p.Back, func(r Register) bool { return r.Reg == r10 }) {
		t.Error("gets r10 back, which belongs to nobody")
	}
	for i, v := range old.vars {
		if w := p.Target.vars[i]; w.name != v.name || w.off != v.off {
			t.Errorf("%s is at %d, but the new code looks for %s at %d", v.name, v.off, w.name, w.off)
		}
	}
}

// With its first array, gcc has a function check its frame before it returns.
// (An int would end where the array begins, and &seed+1 looks like the array.)
func TestFirstArray(t *testing.T) { onHost(t, testFirstArray) }

func testFirstArray(t *testing.T, cc compiler) {
	const text = `
extern int rest(int);
extern int wide(int *, long);
int run(short seed) {
	if (rest(1)) return 1;
	if (rest(2)) return 2;
	for (;;) {
		seed += 2;
		rest(seed);
	}
}
`
	must := func(f *Func, err error) *Func {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	old := must(cc.compile(text))
	var args []string
	if old.gcc {
		args = append(args, "-fstack-protector-strong")
	}
	new := change(t, text, []string{"\t\trest(seed);\n", "\t\tint more[40] = {seed};\n\t\twide(more, seed);\n"})
	next := must(cc.compile(new, args...))
	e, err := NewEdit(old, old, next)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Direct(next)
	if cc.name == "_run" && err == nil { // a Mac's clang adds the check, too
		t.Fatal("it goes on where the check would fail")
	}
	if cc.name != "_run" && err != nil && !errors.Is(err, ErrMoved) {
		t.Fatal(err)
	}
	if !old.Loose() {
		return
	}
	if p, err := e.Arrange(must(cc.loose(new, next))); err != nil || len(p.Jumps) == 0 {
		t.Errorf("plan %v, error %v", p, err)
	}
}

// gcc has a lambda's function inside of the one that it is in, and what it
// captured behind a pointer.
func TestLambda(t *testing.T) { onHost(t, testLambda) }

func testLambda(t *testing.T, cc compiler) {
	const text = `
extern "C" int rest(int);
extern "C" int wide(int *, long);
extern "C" int begin(int from) {
	long far = from;
	return [from, far] {
		int left = from;
		while (rest(left)) {
			left += far;
		}
		return left;
	}();
}
`
	cc.name = strings.Replace(cc.name, "run", "begin", 1)
	f, _ := cc.file("-c", cc.source(text))
	for n := range f.Defs {
		if strings.HasSuffix(n, "clEv") {
			cc.name = n
		}
	}
	get := func(text string) *Func {
		t.Helper()
		fn, err := cc.compile(text)
		if err != nil {
			t.Fatal(err)
		}
		return fn
	}
	old := get(text)
	for _, v := range old.vars {
		if v.lost {
			t.Errorf("%s is lost", v.name)
		}
	}
	new := change(t, text, []string{"\t\t\tleft += far;\n", "\t\t\tint more[40] = {1, 2};\n\t\t\tleft += far + wide(more, 3);\n"})
	next := get(new)
	e, err := NewEdit(old, old, next)
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.Direct(next)
	if errors.Is(err, ErrMoved) && old.Loose() {
		loose, lerr := cc.loose(new, next)
		if lerr != nil {
			t.Fatal(lerr)
		}
		p, err = e.Arrange(loose)
	}
	if next.gcc && (err != nil || len(p.Jumps) == 0) {
		t.Errorf("plan %v, error %v", p, err)
	}

	other := get(change(t, text, []string{"[from, far]", "[from, far, more = far]"}))
	if e, err = NewEdit(old, old, other); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Direct(other); err == nil || !strings.HasPrefix(err.Error(), "the type of ") {
		t.Errorf("error %v with another closure, want its type", err)
	}
}
