package e2e

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// closures runs a program that keeps the std::functions that each version of
// its source made. A lambda returns its mark, a number from 7000 on: the last
// two digits say which lambda it is, and the others change with its body.
type closures struct {
	*app
	version, calls int
	made           [][]int     // by version: the lambdas, in the order they are made
	now            map[int]int // by lambda: the mark that it must return
}

var mark = regexp.MustCompile(`\b7\d\d\d\b`)

func startClosures(t *testing.T) *closures { return newClosures(startProgram(t, "closures")) }

func newClosures(a *app) *closures {
	c := &closures{app: a, now: map[int]int{}}
	c.live()
	c.check("at the start")
	return c
}

func (c *closures) read(file string) string {
	b, err := os.ReadFile(filepath.Join(c.dir, file))
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}

func marks(src string) []int {
	var out []int
	for _, s := range mark.FindAllString(src, -1) {
		n, _ := strconv.Atoi(s)
		out = append(out, n)
	}
	return out
}

// live notes what the program must have from now on.
func (c *closures) live() {
	main, header := c.read("main.cpp"), marks(c.read("fn.h"))
	if b, err := os.ReadFile(filepath.Join(c.dir, "new.cpp")); err == nil {
		main = strings.Replace(main, "// Keeps", string(b)+"// Keeps", 1)
	}
	at := func(from, to string) []int {
		_, s, _ := strings.Cut(main, from)
		s, _, _ = strings.Cut(s, to)
		return marks(s)
	}
	var ids []int
	for _, m := range slices.Concat(at("Fn *make", "// Keeps"), at("Fn *any", "\n}"), at("Fn outside", "\n"), at("struct Button", "};\n"), header, header) {
		c.now[m%100] = m
		ids = append(ids, m%100)
	}
	c.made = append(c.made, ids)
}

func (c *closures) check(when string) {
	c.t.Helper()
	var st state
	c.poll("the new version", func() bool {
		st = c.next()
		return st["version"] == itoa(c.version)
	})
	kind := map[string]int{}
	for v, ids := range c.made {
		var got, want []string
		for _, f := range strings.Split(strings.TrimSuffix(st[fmt.Sprint("g", v)], ","), ",") {
			n, same, _ := strings.Cut(f, ":")
			if got = append(got, n); len(got) <= len(ids) {
				id := ids[len(got)-1]
				if was, ok := kind[same]; ok && was != id {
					c.t.Errorf("%s: lambdas %d and %d of version %d have the same type", when, was, id, v)
				}
				kind[same] = id
			}
		}
		for _, id := range ids {
			want = append(want, itoa(c.now[id]))
		}
		if !slices.Equal(got, want) {
			c.t.Fatalf("%s: what version %d made returns\n%v, want\n%v\n%s", when, v, got, want, c.read("main.cpp"))
		}
	}
	if len(kind) != len(c.now) {
		c.t.Errorf("%s: %d types of lambdas, want %d", when, len(kind), len(c.now))
	}
	if n := st.num("calls"); n < c.calls {
		c.t.Errorf("%s: the static in a lambda went from %d to %d", when, c.calls, n)
	} else {
		c.calls = n
	}
}

// save edits main.cpp and makes a new version.
func (c *closures) save(when string, pairs ...string) {
	c.t.Helper()
	next := fmt.Sprintf("version() { return %d; }", c.version+1)
	if said := c.edit("main.cpp", append(pairs, fmt.Sprintf("version() { return %d; }", c.version), next)...); !strings.Contains(said, "✓ patched") {
		c.t.Fatalf("%s: %s", when, said)
	}
	c.version++
	c.live()
	c.check(when)
}

func (c *closures) refused(when, why string, pairs ...string) {
	c.t.Helper()
	if said := c.edit("main.cpp", pairs...); !strings.Contains(said, "not patched") || !strings.Contains(said, why) {
		c.t.Errorf("%s: %s", when, said)
	}
	c.check(when)
	var back []string
	for i := len(pairs) - 2; i >= 0; i -= 2 {
		back = append(back, pairs[i+1], pairs[i])
	}
	if said := c.edit("main.cpp", back...); !strings.Contains(said, "no function changed") {
		c.t.Errorf("%s, and back: %s", when, said)
	}
}

func TestClosures(t *testing.T) {
	t.Parallel()
	c := startClosures(t)
	one, two, three, four := "\t*to++ = [a](int x) { return x + a + 7001; };\n", "\t*to++ = [a](int x) { return x * a + 7002; };\n", "\t*to++ = [b](int x) { return x + b + 7003; };\n", "\t*to++ = [a, b](int x) { return (x ^ a ^ b) + 7004; };\n"
	c.save("one before", one, "\t*to++ = [a](int x) { return x - a * 2 + 7005; };\n"+one)
	c.save("one after, and a change", four, four+"\t*to++ = [a](int x) { return x - a * 3 + 7006; };\n", "x + b + 7003", "x * b + 7103")
	c.save("one less", two, "")
	c.save("another order", one, "", strings.Replace(three, "+ b + 7003", "* b + 7103", 1), strings.Replace(three, "+ b + 7003", "* b + 7103", 1)+one)
	c.save("the removed one is back, with one more", four, two+four+"\t*to++ = [](int x) { return x + 7007; };\n")
	c.save("a change", "x * a + 7002", "x * a * 2 + 7102")
	c.refused("other captures", "the captures of a lambda changed: make(", "[](int x) { return x + 7007; }", "[a](int x) { return x + a + 7107; }")
	c.refused("two changes at once", "can't tell them apart: make(", "x + a + 7001", "x * a * 2 + 7101", "x * a * 2 + 7102", "x + a + 7202")
	c.save("in another function", one, "", "\t*to++ = [a](int x) { return x - a + 7011; };\n", strings.Replace(one, "7001", "7021", 1)+"\t*to++ = [a](int x) { return x - a + 7011; };\n")
	c.save("nested", "[](int x) { return x + 7007; }", "[](int x) { return [x](int y) { return x + y; }(3) + 7107 - 3; }")
	c.save("one more nested", "return [x](int y) { return x + y; }(3) + 7107 - 3", "return [x](int y) { return x * y; }(3) + [x](int y) { return x + y; }(3) + 7207 - 3")
	c.save("around the others", "Fn outside", "static int half(int x) { return [x] { return x / 2; }(); }\nFn outside",
		"\t*to++ = [a](int x) { return x + a + 7051; };\n", "\t*to++ = [a](int x) { return x + half(a) - 0 * a + 7052; };\n\t*to++ = [a](int x) { return x + a + 7051; };\n")

	// The lambdas of an inline function that two files have.
	for _, e := range [][2]string{
		{"\t*to++ = [a](int x) { return x + a + 7081; };\n", "\t*to++ = [a](int x) { return x * a + 7082; };\n\t*to++ = [a](int x) { return x + a + 7081; };\n"},
		{"x + a + 7081", "x + a * 2 + 7181"},
		{"\t*to++ = [a](int x) { return x * a + 7082; };\n", ""},
	} {
		if said := c.edit("fn.h", e[0], e[1]); !strings.Contains(said, "✓ patched") {
			t.Fatalf("fn.h: %s", said)
		}
		c.save("a header")
	}
}

// Random edits. Whatever goes in, each closure runs the code of its lambda.
func TestRandomClosures(t *testing.T) {
	t.Parallel()
	c := startClosures(t)
	seed := rand.Uint64()
	r := rand.New(rand.NewPCG(seed, 0))
	t.Logf("seed %d", seed)
	last := 20
	for n := range 14 {
		main := c.read("main.cpp")
		_, rest, _ := strings.Cut(main, "Fn *make(Fn *to, int a, long b) {\n")
		body, _, _ := strings.Cut(rest, "\treturn to;\n")
		l := strings.SplitAfter(body, "\n")
		l = l[:len(l)-1]
		what := []string{"add", "add", "remove", "move", "change"}[r.IntN(5)]
		op := []string{"x + 1", "x * 1", "x ^ 1", "x - 1"}[r.IntN(4)]
		i := r.IntN(len(l))
		if what == "remove" && len(l) < 3 {
			what = "add"
		}
		switch what {
		case "add":
			last++
			l = slices.Insert(l, i, fmt.Sprintf("\t*to++ = [%s](int x) { return x + 0 * (%s) + 70%d; };\n", []string{"a", "b", "a, b", ""}[r.IntN(4)], op, last))
		case "remove":
			l = slices.Delete(l, i, i+1)
		case "move":
			line := l[i]
			l = slices.Insert(slices.Delete(l, i, i+1), r.IntN(len(l)), line)
		case "change":
			m := marks(l[i])[0]
			to := 7000 + (m-7000+100)%1000
			l[i] = strings.Replace(l[i], fmt.Sprint(m), fmt.Sprintf("0 * (%s) + %d", op, to), 1)
		}
		c.save(fmt.Sprintf("save %d, %s", n, what), body, strings.Join(l, ""))
	}
}

// A coroutine that waits goes on in the code it began with. One that begins
// after a save has the new code, unless both would share an object of a changed type.
func TestChangedCoroutine(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "coroutines", func(string) []string { return []string{"-std=c++20", "-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	check := func(scale int) {
		t.Helper()
		st := a.next()
		a.want(st, "count", itoa((1000+st.num("tick"))*scale), "twice", itoa(2*st.num("tick")))
	}
	check(1)
	for _, e := range [][2]string{{"from + i;", "from + i * 2;"}, {"by * i;", "by + i;"}} {
		said := a.edit("main.cpp", e[0], e[1])
		if a.patched(said, "*"); !strings.Contains(said, "go on in their old code until they end: ") {
			t.Errorf("%s: %s", e[1], said)
		}
		check(1)
		a.edit("main.cpp", e[1], e[0])
	}
	if said := a.edit("main.cpp", "int v = 0;", "long v = 0;", "from + i;", "from + i * 2;"); !strings.Contains(said, "not patched") || !strings.Contains(said, "the layout of ") {
		t.Errorf("another promise type: %s", said)
	}
	a.edit("main.cpp", "long v = 0;", "int v = 0;", "from + i * 2;", "from + i;")
	check(1)
	a.patched(a.edit("main.cpp", "return x;", "return x * 3;"), "scale(int)")
	check(3)
	a.patched(a.edit("main.cpp", "// START", "auto more = [](int by) -> Gen { co_yield by; };\n\tmore(1);"), "start()", "*")
	check(3)
}
