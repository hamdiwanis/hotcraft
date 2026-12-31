package e2e

import (
	"os"
	"strings"
	"testing"
)

var levels = []string{"-Og", "-O1", "-O2", "-O3", "-Os"}

// change is an edit, and what the program prints after it.
type change struct {
	name, file, old, new string
	worked               func(state) bool
}

func is(k, v string) func(state) bool { return func(s state) bool { return s[k] == v } }

func TestLevels(t *testing.T) {
	t.Parallel()
	changes := []change{
		{"a string", "main.cpp", `"v1"`, `"v2"`, is("label", "v2")},
		{"a function with state", "main.cpp", "return calls;", "return calls + 1000000;", func(s state) bool { return s.num("calls") > 1000000 }},
		{"a function called through a pointer", "main.cpp", "x * 2", "x * 200", is("twice", "1000")},
		{"a table of constants", "main.cpp", "{10, 20, 30, 40}", "{10, 21, 30, 40}", is("lookup", "21")},
		{"a lambda", "main.cpp", "return base + x;", "return base + x + 1000;", is("callback", "1606")},
		{"a virtual function", "other.cpp", "side * side", "side * side + 1", is("area", "10")},
		{"a catch block", "other.cpp", "* 10 - unwound", "* 100 - unwound", is("guarded", "2/-301")},
		{"an inline function in a header", "app.h", "x * 1", "x * 3", is("scaled", "21")},
		{"a C function", "util.c", "next_id * 1000", "next_id * 100000000", func(s state) bool { return len(s["c"]) > len("700000000") }},
	}
	for _, l := range append([]string{"-O0"}, levels...) {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "app", func(string) []string { return []string{"-g", l} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			works := a.changes(changes)
			if l == "-O0" && works != len(changes) {
				t.Errorf("only %d of %d changes work in a debug build", works, len(changes))
			}
		})
	}
}

// changes makes each change and takes it back. It returns how many worked. The
// others must be refused, with a reason.
func (a *app) changes(changes []change) (works int) {
	a.t.Helper()
	for _, c := range changes {
		before := a.next()
		if c.worked(before) {
			a.t.Fatalf("%s: already there: %v", c.name, before)
		}
		said := a.edit(c.file, c.old, c.new)
		now := a.next()
		first, _, _ := strings.Cut(said, "\n")
		switch {
		case strings.HasPrefix(first, "hcc ✓ patched"):
			if works++; !c.worked(now) {
				a.t.Errorf("%s: said to be patched, without effect: %s\n%v", c.name, said, now)
			}
		case !strings.HasPrefix(first, "hcc ↻ not patched"):
			a.t.Errorf("%s: neither patched nor refused: %s", c.name, said)
		case !strings.Contains(said, "\n      "):
			a.t.Errorf("%s: refused without a reason: %s", c.name, said)
		case c.worked(now):
			a.t.Errorf("%s: refused, but it has an effect", c.name)
		}
		a.t.Logf("%s: %s", c.name, said)
		if said = a.edit(c.file, c.new, c.old); strings.Contains(said, "✗") {
			a.t.Errorf("%s: taking it back: %s", c.name, said)
		}
		if now = a.next(); c.worked(now) && !strings.Contains(said, "↻") {
			a.t.Errorf("%s: still there after taking it back: %s\n%v", c.name, said, now)
		}
		if now["pid"] != before["pid"] || now.num("counter") <= before.num("counter") {
			a.t.Errorf("%s: lost state: %v, before %v", c.name, now, before)
		}
	}
	return works
}
