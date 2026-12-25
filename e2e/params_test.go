package e2e

import (
	"strings"
	"testing"
)

// keep can't go on in its new code, and its old code goes on calling functions
// the old way.
func TestParameters(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "params")
	pid := a.next()["pid"]
	a.want(a.next(), "step", "2", "kept", "2", "outer", "11", "other", "21", "down", "7", "handler", "8")
	for _, c := range [][]string{
		{"main.c", "int step(int n) { return n + 1; }", "int step(int n, int by) { return n + by; }", "step(10)", "step(10, 100)", "step(1),", "step(1, 100),", "step(1) + 0", "step(1, 100) + 0"},
		{"other.c", "step(20)", "step(20, 5)"},
	} {
		if said := a.edit(c[0], c[1:]...); !strings.Contains(said, "compile error") {
			t.Errorf("without the header: %q", said)
		}
	}
	a.patched(a.edit("step.h", "int step(int n)", "int step(int n, int by)"), "keep", "main", "other", "outer", "step")
	a.poll("the new loop", func() bool { return a.next()["step"] == "101" })
	a.want(a.next(), "kept", "2", "outer", "110", "other", "25", "pid", pid)
	a.patched(a.edit("main.c", "return n + by", "return n + by * 2"), "step")
	a.want(a.next(), "step", "201", "kept", "2", "outer", "210", "other", "30", "pid", pid)
	a.patched(a.edit("main.c", "down(int n) { return n ? down(n - 1) : 7; }", "down(int n, int end) { return n ? down(n - 1, end) : end; }",
		"down(3)", "down(3, 9)"), "down", "main")
	a.poll("the new loop", func() bool { return a.next()["down"] == "9" })
	a.want(a.next(), "pid", pid)

	for _, c := range []struct {
		why   string
		pairs []string
	}{
		{"the type of handler changed", []string{"twice(int n) { return 2 * n; }", "twice(long n) { return 3 * n; }", "(*handler)(int)", "(*handler)(long)"}},
		{"the parameters or the result of twice changed, and handler points to it", []string{"twice(int n) { return 2 * n; }", "twice(long n) { return 3 * n; }", "= twice;", "= (int (*)(int))twice;"}},
		{"the parameters or the result of half changed, and outer takes its address", []string{"half(int n) { return n / 2; }", "half(long n) { return n / 3; }", "(*f)(int)", "(*f)(long)"}},
	} {
		if said := a.edit("main.c", c.pairs...); !strings.Contains(said, c.why) {
			t.Errorf("want %q, got %q", c.why, said)
		}
		a.want(a.next(), "handler", "8", "outer", "210", "pid", pid)
		var back []string
		for i := 0; i < len(c.pairs); i += 2 {
			back = append(back, c.pairs[i+1], c.pairs[i])
		}
		a.edit("main.c", back...)
	}
}
