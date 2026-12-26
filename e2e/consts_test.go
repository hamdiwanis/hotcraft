package e2e

import (
	"strings"
	"testing"
)

func TestConstsOfOtherFiles(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "consts")
	pid := a.next()["pid"]
	a.patched(a.edit("table.c", "limits[3] = {1, 2, 3}", "limits[3] = {1, 2, 30}"), "sum")
	a.want(a.next(), "sum", "33", "count", "6")
	if said := a.edit("table.c", "longer[] = {1, 2, 3}", "longer[] = {1, 2, 3, 4}"); !strings.Contains(said, "the type of longer changed") {
		t.Errorf("a longer table: %q", said)
	}
	a.edit("table.c", "longer[] = {1, 2, 3, 4}", "longer[] = {1, 2, 3}")
	a.patched(a.edit("table.c", "longer[] = {1, 2, 3}", "longer[] = {1, 2, 4}"), "count")
	a.want(a.next(), "sum", "33", "count", "7")
	a.patched(a.edit("table.c", `{"one", twice}`, `{"two", thrice}`), "call", "name")
	a.want(a.next(), "name", "two", "call", "30")
	a.patched(a.edit("table.c", "return 3 * n", "return 4 * n"), "thrice")
	a.patched(a.edit("main.c", "entries[0]->fn(10)", "entries[0]->fn(100)"), "call")
	a.want(a.next(), "sum", "33", "count", "7", "call", "400", "pid", pid)

	if said := a.edit("table.c", "held = 5", "held = 6"); !strings.Contains(said, "not patched") || !strings.Contains(said, "holder holds the address of held, which moves") {
		t.Errorf("a pointer to a constant: %q", said)
	}
	a.want(a.next(), "hold", "5", "pid", pid)
}

func TestStoredPointersToConsts(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "pointers")
	pid := a.next()["pid"]
	for _, c := range []struct{ old, new, why string }{
		{"table = {twice, 1}", "table = {twice, 2}", "registered points to table, which changed"},
		{"boxed[2] = {1, 1}", "boxed[2] = {1, 2}", "the program has stored a pointer to boxed, which changed"},
		{"own = 1", "own = 2", "the program has stored a pointer to own, which changed"},
		{"packed[2] = {1, 1}", "packed[2] = {1, 2}", "the program has stored a pointer to packed, which changed"},
		{"tagged[2] = {1, 1}", "tagged[2] = {1, 2}", "the program has stored a pointer to tagged, which changed"},
	} {
		if said := a.edit("main.c", c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
			t.Errorf("want %q, got %q", c.why, said)
		}
		a.want(a.next(), "use", "2", "box", "1", "own", "1", "packed", "1", "tagged", "1", "pid", pid)
		a.edit("main.c", c.new, c.old)
	}
	for i := 1; i < 6; i++ {
		a.patched(a.edit("main.c", "passed = "+itoa(i), "passed = "+itoa(i+1)), "step")
		a.next()
		a.want(a.next(), "shown", itoa(i+1), "pid", pid)
	}

	a.patched(a.edit("main.c", "static int use(void) { ", "static const int extra = 1;\nstatic const int *again;\nstatic int use(void) {\n  again = &extra;\n  "), "use")
	a.next()
	if said := a.edit("main.c", "extra = 1", "extra = 2"); !strings.Contains(said, "again points to extra, which changed") {
		t.Errorf("a pointer that an edit added: %q", said)
	}
}
