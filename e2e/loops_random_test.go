package e2e

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestRandomLoops makes programs that never leave a loop, edits them while
// they run, and works out by itself what each round of the loop has to print.
func TestRandomLoops(t *testing.T) {
	rounds := 6
	if n, err := strconv.Atoi(os.Getenv("HOTCRAFT_ROUNDS")); err == nil {
		rounds = n
	}
	first := uint64(1)
	if n, err := strconv.ParseUint(os.Getenv("HOTCRAFT_SEED"), 10, 64); err == nil {
		first = n
	}
	for i := range rounds {
		seed := first + uint64(i)
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			randomLoop(t, seed)
		})
	}
}

func randomLoop(t *testing.T, seed uint64) {
	g := &gen{Rand: rand.New(rand.NewPCG(seed, 0)), cpp: seed%2 == 0, asm: seed%4 == 1, inline: seed%4 >= 2}
	p := g.program()
	if seed%3 == 0 {
		p.static, p.threads = true, 3
		p.stack = []int{0, 64 << 10, 128 << 10}[seed/3%3]
	}
	file := "loop.c"
	if g.cpp {
		file = "loop.cpp"
	}
	versions := []*loopProg{p}
	other := func(n int) string { return fmt.Sprintf("extern const int other[2];\nconst int other[2] = {%d};\n", n) }
	a := buildFiles(t, map[string]string{file: p.source(), "other-" + file: other(0)}, func(string) []string { return []string{"-g", "-O0"} })
	a.start("off", nil, a.dir)
	next := func(me int) (st state) {
		n := len(a.snapshot(&a.out))
		a.poll("a thread to print", func() bool {
			lines := a.snapshot(&a.out)
			i := slices.IndexFunc(lines[min(n+1, len(lines)):], func(l string) bool { return strings.HasSuffix(l, fmt.Sprintf(" me=%d.", me)) })
			if i >= 0 {
				st = parse(lines[n+1+i])
			}
			return i >= 0
		})
		return st
	}
	hold := filepath.Join(a.dir, "hold")
	pid := next(0)["pid"]
	moved, always := 0, true
	was := p // before an edit that can't reach the running loop
	const edits = 12
	behind := false // the running loop has old code
	texts := map[string]string{file: p.source(), "other-" + file: other(0)}
	for i := range edits {
		name, text, key, tag := file, "", "tag", ""
		last, count := *p, len(versions)
		if i%3 == 0 { // the loop's own code stays the same
			name, text, key, tag = "other-"+file, other(i+1), "other", strconv.Itoa(i+1)
		} else {
			if p = was; i%6 == 4 {
				q := *p
				q.tag, q.early = len(versions), 1+g.IntN(3)
				p = &q
			} else {
				p = g.edit(p, len(versions))
				was = p
			}
			versions = append(versions, p)
			text, tag = p.source(), strconv.Itoa(p.tag)
		}
		if p.threads > 1 && i%4 == 1 { // the other threads miss a few saves
			os.WriteFile(hold, nil, 0o600)
			always = true
			time.Sleep(20 * time.Millisecond)
		}
		from := a.settled()
		a.save(filepath.Join(a.dir, name), text)
		var said string
		var notes int // that belong to earlier saves
		a.poll("hotcraft to handle the save", func() bool {
			log := a.snapshot(&a.log)[from:]
			i := slices.IndexFunc(log, func(l string) bool { return strings.Contains(l, "hcc ") && !strings.Contains(l, "hcc ·") })
			if i >= 0 {
				said = log[i]
				a.mu.Lock()
				notes = a.noted[from+i]
				a.mu.Unlock()
			}
			return i >= 0
		})
		stays := strings.Contains(said, "main keeps its old code")
		if behind && strings.Contains(said, "a restart is needed") { // its old code may not go with the new
			t.Logf("version %d: %s", p.tag, said)
			versions, p, was = versions[:count], &last, &last
			a.save(filepath.Join(a.dir, name), texts[name])
			continue
		}
		texts[name] = text
		if !stays && !strings.Contains(said, "✓ patched ") {
			t.Fatalf("not patched: %s", said)
		}
		if !stays && !strings.Contains(said, "moved") {
			a.poll("a word about the old code", func() bool { return len(a.snapshot(&a.notes)) > notes })
			said = a.snapshot(&a.notes)[notes]
			stays = strings.Contains(said, "still running its old code") && !strings.Contains(said, "leaves that loop")
			t.Logf("version %d: %s", p.tag, said)
		}
		if behind = stays; stays {
			always = false
			if next(0)[key] == tag {
				t.Errorf("version %d runs, but hotcraft said %q", p.tag, said)
			}
		} else {
			moved++
			if p.early != 0 {
				t.Errorf("version %d changes only what ran before the loop, but hotcraft said %q", p.tag, said)
			}
			a.poll("the new code", func() bool { return next(0)[key] == tag })
		}
		if p.threads > 1 && i%4 == 3 {
			os.Remove(hold)
			for me := range p.threads {
				next(me)
				if always {
					a.poll("the new code in every thread", func() bool { return next(me)[key] == tag })
				}
			}
		}
	}
	if next(0)["pid"] != pid {
		t.Errorf("the program was restarted")
	}
	if p.static {
		os.WriteFile(filepath.Join(a.dir, "stop"), nil, 0o600)
		a.poll("the loops to end", func() bool {
			lines := a.snapshot(&a.out)
			return strings.HasPrefix(lines[len(lines)-1], "kept=")
		})
		if lines := a.snapshot(&a.out); lines[len(lines)-1] != fmt.Sprint("kept=", max(p.threads, 1)) {
			t.Errorf("a loop changed registers of its caller: %s", lines[len(lines)-1])
		}
	}
	t.Logf("%d of %d edits moved the loop", moved, edits)

	lasts := map[string]vars{}
	n := 0
	lines := a.snapshot(&a.out)
	for _, line := range lines[:len(lines)-1] { // the last one may not be complete
		me := parse(line)["me"]
		last := lasts[me]
		tag := parse(line).num("tag")
		if tag < 0 || tag >= len(versions) {
			t.Fatalf("garbage: %s", line)
		}
		line, _, _ = strings.Cut(line, " pid=")
		if last == nil {
			last = versions[tag].start()
		}
		want := possible(versions, int(last["tag"]), tag, last)
		if !slices.ContainsFunc(want, func(w vars) bool { return versions[tag].shows(w) == line }) {
			dir, _ := os.MkdirTemp("", "loop-")
			for i, v := range versions {
				os.WriteFile(filepath.Join(dir, fmt.Sprint(i, "-", file)), []byte(v.source()), 0o644)
			}
			t.Fatalf("round %d with version %d after %d, me=%s\n%s\nwant\n%s\nsources in %s", n, tag, last["tag"], me, line, versions[tag].shows(want[0]), dir)
		}
		i := slices.IndexFunc(want, func(w vars) bool { return versions[tag].shows(w) == line })
		lasts[me] = want[i]
		n++
	}
}

// possible returns what a round may lead to if it began in version from and
// ended in version to. An inner loop may have been left in the middle of its
// rounds, also for a version between these.
func possible(versions []*loopProg, from, to int, last vars) []vars {
	is := versions[to]
	step := func(m *mix) vars {
		v := maps.Clone(last)
		v["tag"] = int64(to)
		is.round(v, m)
		return v
	}
	out := []vars{step(nil)}
	if from == to {
		return out
	}
	for _, s := range is.body {
		if l, ok := s.(*inner); ok {
			var add func(at int, m mix)
			add = func(at int, m mix) {
				if len(m.parts) > 0 {
					out = append(out, step(&m))
				}
				for ; at < to && len(m.parts) < 3; at++ {
					for _, o := range versions[at].body {
						if was, ok := o.(*inner); ok && was.id == l.id {
							for k := range 7 {
								add(at+1, mix{l.id, append(slices.Clone(m.parts), part{k + 1, was, versions[at].twist})})
							}
						}
					}
				}
			}
			add(from, mix{id: l.id})
		}
	}
	return out
}

type vars map[string]int64

// mix makes the first rounds of an inner loop run other versions of it.
type mix struct {
	id    int
	parts []part
}

type part struct {
	rounds int
	was    *inner
	twist  int
}

type kind struct {
	c, format string
	fit       func(uint64) int64
}

var kinds = []kind{
	{"int", "%d", func(v uint64) int64 { return int64(int32(v)) }},
	{"long", "%ld", func(v uint64) int64 { return int64(v) }},
	{"short", "%d", func(v uint64) int64 { return int64(int16(v)) }},
	{"unsigned char", "%d", func(v uint64) int64 { return int64(uint8(v)) }},
}

type expr interface {
	c() string
	of(v vars) uint64
	names() []string
}

type num uint64

func (n num) c() string       { return fmt.Sprint(uint64(n), "ul") }
func (n num) of(vars) uint64  { return uint64(n) }
func (n num) names() []string { return nil }

type ref string

func (r ref) c() string        { return "(ul)" + string(r) }
func (r ref) of(v vars) uint64 { return uint64(v[string(r)]) }
func (r ref) names() []string  { return []string{string(r)} }

type item struct{ at expr }

func (x item) c() string        { return "(ul)arr[(" + x.at.c() + ") % 4]" }
func (x item) of(v vars) uint64 { return uint64(v[fmt.Sprintf("arr[%d]", x.at.of(v)%4)]) }
func (x item) names() []string  { return x.at.names() }

type op struct {
	how  string
	a, b expr
}

func (o op) c() string { return "(" + o.a.c() + " " + o.how + " " + o.b.c() + ")" }
func (o op) of(v vars) uint64 {
	a, b := o.a.of(v), o.b.of(v)
	switch o.how {
	case "+":
		return a + b
	case "-":
		return a - b
	case "*":
		return a * b
	case "^":
		return a ^ b
	}
	return a & b
}
func (o op) names() []string { return append(o.a.names(), o.b.names()...) }

// call is mixed(a, b), a function of the program.
type call struct{ a, b expr }

func (x call) c() string        { return "(ul)mixed(" + x.a.c() + ", " + x.b.c() + ")" }
func (x call) of(v vars) uint64 { return x.a.of(v)*31 + x.b.of(v) ^ 77 }
func (x call) names() []string  { return append(x.a.names(), x.b.names()...) }

// twisted is twist(a, b), which is always inlined.
type twisted struct{ a, b expr }

func (x twisted) c() string        { return "twist(" + x.a.c() + ", " + x.b.c() + ")" }
func (x twisted) of(v vars) uint64 { return (x.a.of(v) - x.b.of(v)) * uint64(v["twist"]) }
func (x twisted) names() []string  { return append(x.a.names(), x.b.names()...) }

type stmt interface {
	c() string
	run(v vars, m *mix, later *[]func())
	uses() []string
	declares() string
}

type assign struct {
	to   string
	kind kind
	e    expr
	new  bool
	via  bool // through a pointer
}

func (s assign) c() string {
	switch {
	case s.new:
		return s.kind.c + " " + s.to + " = " + s.e.c() + ";"
	case s.via:
		return "*way = " + s.e.c() + ";"
	}
	return s.to + " = " + s.e.c() + ";"
}
func (s assign) run(v vars, _ *mix, _ *[]func()) { v[s.to] = s.kind.fit(s.e.of(v)) }
func (s assign) uses() []string {
	if s.new {
		return s.e.names()
	}
	return append(s.e.names(), s.to)
}
func (s assign) declares() string {
	if s.new {
		return s.to
	}
	return ""
}

type choice struct {
	e         expr
	yes, no   stmt
	exception bool
}

func (s choice) c() string {
	if s.exception {
		return "try {\n\t\t\tif (" + s.e.c() + " & 1) throw 5;\n\t\t\t" + s.no.c() + "\n\t\t} catch (int) {\n\t\t\t" + s.yes.c() + "\n\t\t}"
	}
	return "if (" + s.e.c() + " & 1) {\n\t\t\t" + s.yes.c() + "\n\t\t} else {\n\t\t\t" + s.no.c() + "\n\t\t}"
}
func (s choice) run(v vars, m *mix, l *[]func()) {
	if s.e.of(v)&1 != 0 {
		s.yes.run(v, m, l)
	} else {
		s.no.run(v, m, l)
	}
}
func (s choice) uses() []string   { return append(append(s.e.names(), s.yes.uses()...), s.no.uses()...) }
func (s choice) declares() string { return "" }

type inner struct {
	id, count int
	do        stmt
}

func (s *inner) c() string {
	return fmt.Sprintf("for (int i = 0; i < %d; i++) {\n\t\t\t%s\n\t\t}", s.count, s.do.c())
}
func (s *inner) run(v vars, m *mix, l *[]func()) {
	now, n := v["twist"], 0
	defer func() { v["twist"] = now }()
	for i := 0; ; i++ {
		x := s
		if v["twist"] = now; m != nil && m.id == s.id {
			for n < len(m.parts) && i-m.before(n) >= m.parts[n].rounds {
				n++
			}
			if n < len(m.parts) {
				x, v["twist"] = m.parts[n].was, int64(m.parts[n].twist)
			}
		}
		if i >= x.count {
			return
		}
		v["i"] = int64(i)
		x.do.run(v, m, l)
	}
}
func (m *mix) before(n int) (rounds int) {
	for _, p := range m.parts[:n] {
		rounds += p.rounds
	}
	return rounds
}
func (s *inner) uses() []string   { return s.do.uses() }
func (s *inner) declares() string { return "" }

// shadow has a variable with the name of one outside.
type shadow struct {
	name string
	kind kind
	e    expr
	do   stmt
}

func (s shadow) c() string {
	return "{\n\t\t\t" + s.kind.c + " " + s.name + " = " + s.e.c() + ";\n\t\t\t" + s.do.c() + "\n\t\t}"
}
func (s shadow) run(v vars, m *mix, l *[]func()) {
	is, was := s.kind.fit(s.e.of(v)), v[s.name]
	v[s.name] = is
	s.do.run(v, m, l)
	v[s.name] = was
}
func (s shadow) uses() []string   { return append(s.e.names(), s.do.uses()...) }
func (s shadow) declares() string { return "" }

// clobber is assembly code that uses registers which belong to the caller.
type clobber struct {
	e  expr
	to assign
}

func (s clobber) c() string {
	return "{\n\t\t\tlong q = (long)(" + s.e.c() + ");\n\t\t\t__asm__ volatile(CLOBBER(q));\n\t\t\t" + s.to.to + " = q;\n\t\t}"
}
func (s clobber) run(v vars, _ *mix, _ *[]func()) { v[s.to.to] = s.to.kind.fit(s.e.of(v) + 3) }
func (s clobber) uses() []string                  { return append(s.e.names(), s.to.to) }
func (s clobber) declares() string                { return "" }

type many struct {
	e     expr
	cases []stmt
}

func (s many) c() string {
	b := fmt.Sprintf("switch (%s %% %d) {\n", s.e.c(), len(s.cases)+1)
	for i, x := range s.cases {
		b += fmt.Sprintf("\t\tcase %d:\n\t\t\t%s\n\t\t\tbreak;\n", i, x.c())
	}
	return b + "\t\t}"
}
func (s many) run(v vars, m *mix, l *[]func()) {
	if n := s.e.of(v) % uint64(len(s.cases)+1); n < uint64(len(s.cases)) {
		s.cases[n].run(v, m, l)
	}
}
func (s many) uses() []string {
	out := s.e.names()
	for _, x := range s.cases {
		out = append(out, x.uses()...)
	}
	return out
}
func (s many) declares() string { return "" }

// guard is an object that changes a variable again when its scope ends.
type guard struct {
	name, of string
	kind     kind
}

func (s guard) c() string { return fmt.Sprintf("Guard<%s> %s(&%s);", s.kind.c, s.name, s.of) }
func (s guard) run(v vars, _ *mix, later *[]func()) {
	v[s.of] = s.kind.fit(uint64(v[s.of]) + 3)
	*later = append(*later, func() { v[s.of] = s.kind.fit(uint64(v[s.of]) ^ 9) })
}
func (s guard) uses() []string   { return nil }
func (s guard) declares() string { return s.name }

// pair is a function's result that doesn't fit into registers.
type pair struct {
	name string
	a    expr
	to   assign
}

func (s pair) c() string {
	return fmt.Sprintf("struct big %s = wide(%s);\n\t\t%s", s.name, s.a.c(), s.to.c())
}
func (s pair) run(v vars, m *mix, l *[]func()) {
	n := s.a.of(v)
	v[s.name+".a"], v[s.name+".d"] = int64(n+1), int64(n*3)
	s.to.run(v, m, l)
}
func (s pair) uses() []string {
	return slices.DeleteFunc(append(s.a.names(), s.to.uses()...), func(n string) bool { return strings.HasPrefix(n, s.name+".") })
}
func (s pair) declares() string { return s.name }

type loopProg struct {
	cpp    bool
	shape  int
	static bool // the loop isn't in main
	tag    int
	limit  int
	decls  []string
	begin  vars
	kinds  map[string]kind
	shown  []string
	body   []stmt
	nap    int // after which statement it sleeps
	turn   int // before which statement it counts the round, if the loop doesn't

	twist   int
	early   int // how the code before the loop differs
	threads int // that run the loop, if not only main
	stack   int
}

func (p *loopProg) start() vars { return maps.Clone(p.begin) }

// round runs the loop's body once, up to its last line of output, after what
// the round before still had to do.
func (p *loopProg) round(v vars, m *mix) {
	var later []func()
	v["more"], v["twist"] = v["n"], int64(p.twist)
	for i, s := range p.body {
		if i == p.turn {
			v["n"]++
		}
		s.run(v, m, &later)
	}
	shown := vars{}
	for _, n := range p.shown {
		shown["show "+n] = v[n]
	}
	slices.Reverse(later)
	for _, f := range later {
		f()
	}
	maps.Copy(v, shown)
}

func (p *loopProg) shows(v vars) string {
	b := fmt.Sprintf("tag=%d", v["tag"])
	for _, n := range p.shown {
		b += fmt.Sprintf(" %s=%d", n, v["show "+n])
	}
	return b
}

func (p *loopProg) source() string {
	b := `#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>
#ifdef __x86_64__
#define CLOBBER(q) "mov %0, %%rbx; mov %%rbx, %%r13; lea 3(%%r13), %0" : "+r"(q) : : "rbx", "r13"
#define REGISTERS(R) R(a, "rbx") R(b, "r12") R(c, "r13") R(d, "r14") R(e, "r15")
#else
#define CLOBBER(q) "mov x19, %0\n add %0, x19, #3" : "+r"(q) : : "x19"
#define REGISTERS(R) R(a, "x19") R(b, "x20") R(c, "x21") R(d, "x22") R(e, "x23")
#endif
#define INLINE static inline __attribute__((always_inline))
typedef unsigned long ul;
struct big { long a, b, c, d; };
struct two { int x; long y; };
extern const int other[2];
static long mixed(ul a, ul b) { return (long)(((a * 31) + b) ^ 77); }
static struct big wide(ul n) { struct big r = {(long)(n + 1), 0, 0, (long)(n * 3)}; return r; }
static volatile int over;
static void rest(int me) {
	while (me && access("hold", F_OK) == 0) usleep(500);
	if (access("stop", F_OK) == 0) over = 1;
	usleep(500);
}
`
	b += fmt.Sprintf("INLINE ul twist(ul a, ul b) { ul c = a - b; return c * %d; }\n", p.twist)
	b += "INLINE long less(long a, long b) { return " + []string{"a - b", "a - b", "b - a", "a - b"}[p.early] + "; }\n"
	if p.cpp {
		b += `template <class T> struct Guard {
	T *p;
	Guard(T *p) : p(p) { *p = (T)((ul)*p + 3); }
	~Guard() { *p = (T)((ul)*p ^ 9); }
};
// gcc leaves the C++ library out of a program that doesn't need it.
void needed() { try { throw 5; } catch (int) {} }
`
	}
	if p.static {
		b += "static int spin(int pa, long pb, int me) {\n"
	} else {
		b += "int main(int argc, char **argv) {\n\tint pa = 5, me = 0;\n\tlong pb = 7;\n\tif (chdir(argv[argc - 1])) return 1;\n"
	}
	b += "\tlong x = 10, base = 0;\n" + []string{
		"\t{ long x = 20; x++; base = less(x, 3); }\n",
		"\t{ long x = 20; x++; } base = less(x, 3);\n",
		"\t{ long x = 20; x++; base = less(x, 3); }\n",
		"\t{ long x = 20; x++; base = less(3, x); }\n",
	}[p.early]
	for _, d := range p.decls {
		b += "\t" + d + "\n"
	}
	cond := fmt.Sprintf("n < %d", 1000000000+p.limit)
	switch p.shape {
	case 0:
		b += "\twhile (" + cond + ") {\n"
	case 1:
		b += "\tfor (;;) {\n"
	case 2:
		b += "\tdo {\n"
	case 3:
		b += "\tfor (int more = 0; more" + cond[1:] + "; more++, n++) {\n"
	}
	for i, s := range p.body {
		if i == p.turn && p.shape != 3 {
			b += "\t\tn++;\n"
		}
		b += "\t\t" + s.c() + "\n"
		if i == p.nap {
			b += "\t\trest(me);\n"
		}
	}
	format, args := fmt.Sprintf("tag=%d", p.tag), ""
	for _, n := range p.shown {
		format += " " + n + "=" + p.kinds[n].format
		args += ", " + n
	}
	b += "\t\tprintf(\"" + format + " pid=%d other=%d me=%d.\\n\"" + args + ", (int)getpid(), other[0], me);\n\t\tfflush(stdout);\n"
	if p.static {
		b += "\t\tif (over) break;\n"
	}
	if p.shape == 2 {
		b += "\t} while (" + cond + ");\n"
	} else {
		b += "\t}\n"
	}
	b += "\treturn n;\n}\n"
	if p.static {
		b += `#define SET(n, r) register long n __asm__(r) = 77;
#define KEEP(n, r) __asm__ volatile("" : "+r"(n));
#define SAME(n, r) && n == 77
#ifdef __clang__ // it doesn't keep them there
#undef REGISTERS
#define REGISTERS(R)
#endif
static void *run(void *me) {
	REGISTERS(SET)
	REGISTERS(KEEP)
	spin(5, 7, (int)(long)me);
	REGISTERS(KEEP)
	return (void *)(long)(1 REGISTERS(SAME));
}
int main(int argc, char **argv) {
	long kept = 0;
	if (chdir(argv[argc - 1])) return 1;
`
		if p.threads == 0 {
			b += "\tkept = (long)run(0);\n"
		} else {
			b += fmt.Sprintf(`	pthread_t all[%d];
	pthread_attr_t at;
	pthread_attr_init(&at);
	if (%d) pthread_attr_setstacksize(&at, %[2]d);
	for (long i = 0; i < %[1]d; i++) pthread_create(&all[i], &at, run, (void *)i);
	for (int i = 0; i < %[1]d; i++) {
		void *r;
		pthread_join(all[i], &r);
		kept += (long)r;
	}
`, p.threads, p.stack)
		}
		b += "\tprintf(\"kept=%ld\\n\", kept);\n\tfflush(stdout);\n\tfor (;;) pause();\n}\n"
	}
	return b
}

type gen struct {
	*rand.Rand
	cpp    bool
	asm    bool
	inline bool
	outer  []string
	kinds  map[string]kind
	count  int
}

func (g *gen) program() *loopProg {
	p := &loopProg{cpp: g.cpp, shape: g.IntN(4), static: g.IntN(2) == 0, begin: vars{"n": 0, "pa": 5, "pb": 7, "base": 18}, twist: 3}
	g.kinds = map[string]kind{"n": kinds[0], "pa": kinds[0], "pb": kinds[1], "s.x": kinds[0], "s.y": kinds[1], "far": kinds[1], "more": kinds[0], "base": kinds[1]}
	names := []string{"a", "b", "c", "d", "e"}
	p.decls = append(p.decls, fmt.Sprintf("int n = %d;", p.shape/3))
	for i, n := range names {
		k, v := kinds[g.IntN(len(kinds))], int64(g.IntN(100))
		g.kinds[n], p.begin[n] = k, v
		p.decls = append(p.decls, fmt.Sprintf("%s %s = %d;", k.c, n, v))
		if i == 2 {
			p.decls = append(p.decls, "int arr[4] = {1, 2, 3, 4};", "struct two s = {3, 4};", "long far = 6;", "long *way = &far;")
		}
	}
	for i := range 4 {
		n := fmt.Sprintf("arr[%d]", i)
		g.kinds[n], p.begin[n] = kinds[0], int64(i+1)
		names = append(names, n)
	}
	p.begin["s.x"], p.begin["s.y"], p.begin["far"] = 3, 4, 6
	g.outer = append(names, "pa", "pb", "s.x", "s.y", "far")
	p.shown = append([]string{"n", "base"}, g.outer...)
	if p.shape == 3 {
		p.shown = append(p.shown, "more")
	}
	p.kinds = g.kinds
	for range 4 + g.IntN(6) {
		p.body = append(p.body, g.stmt(p.body))
	}
	p.nap = g.IntN(len(p.body))
	return p
}

func (g *gen) expr(names []string, depth int) expr {
	switch n := g.IntN(11); {
	case depth == 0 && n < 3:
		return num(g.IntN(200))
	case depth == 0:
		return ref(names[g.IntN(len(names))])
	case n < 1:
		return item{g.expr(names, depth-1)}
	case n < 3:
		return call{g.expr(names, depth-1), g.expr(names, depth-1)}
	case n == 10 && g.inline:
		return twisted{g.expr(names, depth-1), g.expr(names, depth-1)}
	}
	how := []string{"+", "-", "*", "^", "&", "+"}[g.IntN(6)]
	return op{how, g.expr(names, depth-1), g.expr(names, depth-1)}
}

func (g *gen) assign(names []string) assign {
	to := g.outer[g.IntN(len(g.outer))]
	return assign{to: to, kind: g.kinds[to], e: g.expr(names, 1+g.IntN(2)), via: to == "far" && g.IntN(2) == 0}
}

// stmt makes a statement that may use what the body declares before it.
func (g *gen) stmt(before []stmt) stmt {
	names := slices.Clone(g.outer)
	for _, s := range before {
		if _, ok := s.(assign); ok && s.declares() != "" {
			names = append(names, s.declares())
		}
	}
	g.count++
	id := g.count
	switch n := g.IntN(24); {
	case n >= 22 && g.asm:
		return clobber{g.expr(names, 1), g.assign(names)}
	case n >= 20:
		return g.shadow(names, 2)
	case n < 4:
		k := kinds[g.IntN(len(kinds))]
		return assign{to: fmt.Sprint("t", id), kind: k, e: g.expr(names, 1), new: true}
	case n < 7:
		return &inner{id, 1 + g.IntN(6), g.assign(append(names, "i"))}
	case n < 10:
		return choice{g.expr(names, 1), g.assign(names), g.assign(names), g.cpp && g.IntN(2) == 0}
	case n < 12:
		s := many{e: g.expr(names, 1)}
		for range 3 + g.IntN(4) {
			s.cases = append(s.cases, g.assign(names))
		}
		return s
	case n < 14:
		s := pair{name: fmt.Sprint("t", id), a: g.expr(names, 1), to: g.assign(names)}
		s.to.e = op{"+", ref(s.name + ".a"), op{"^", ref(s.name + ".d"), s.to.e}}
		return s
	case n < 16 && g.cpp:
		of := g.outer[g.IntN(len(g.outer))]
		return guard{fmt.Sprint("t", id), of, g.kinds[of]}
	}
	return g.assign(names)
}

func (g *gen) shadow(names []string, depth int) stmt {
	s := shadow{name: []string{"a", "b", "c", "d", "e", "pa", "pb"}[g.IntN(7)], kind: kinds[g.IntN(len(kinds))]}
	s.e = g.expr(slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == s.name }), 1)
	if depth > 1 && g.IntN(2) == 0 {
		s.do = g.shadow(names, depth-1)
		return s
	}
	s.do = g.assign(append(names, s.name, s.name, s.name))
	return s
}

// edit changes a program as someone who works on it might.
func (g *gen) edit(p *loopProg, tag int) *loopProg {
	for {
		q := *p
		q.tag, q.body = tag, slices.Clone(p.body)
		i := g.IntN(len(q.body))
		switch n := g.IntN(10); {
		case n < 4:
			q.body = slices.Insert(q.body, i, g.stmt(q.body[:i]))
			q.nap += 1 - min(1, max(0, i-q.nap))
			if p.shape != 3 && (i < q.turn || i == q.turn && g.IntN(2) == 0) {
				q.turn++
			}
		case n < 6 && len(q.body) > 2:
			q.body = slices.Delete(q.body, i, i+1)
			q.nap = min(q.nap, len(q.body)-1)
			if i < q.turn {
				q.turn--
			}
			q.turn = min(q.turn, len(q.body)-1)
		case n < 7 && i > 0:
			q.body[i], q.body[i-1] = q.body[i-1], q.body[i]
		case n < 8 && g.IntN(2) == 0:
			q.twist++
		case n < 8:
			q.limit++
		default:
			if l, ok := q.body[i].(*inner); ok {
				c := *l
				c.count = 1 + g.IntN(6)
				q.body[i] = &c
			} else {
				q.body[i] = g.stmt(q.body[:i])
			}
		}
		known := map[string]bool{}
		fine := true
		for _, s := range q.body {
			for _, n := range s.uses() {
				if n, _, _ = strings.Cut(n, "."); n[0] == 't' {
					fine = fine && known[n]
				}
			}
			known[s.declares()] = true
		}
		if fine {
			return &q
		}
	}
}
