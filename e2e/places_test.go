package e2e

import (
	"os"
	"strings"
	"testing"
)

// TestPlaces makes edits after which what the program has isn't what the new
// code expects at its address.
func TestPlaces(t *testing.T) {
	t.Parallel()
	a := build(t, "places")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	const check, bump = "static int check() { return 0; }", "static int bump() { return 0; }"
	for _, c := range []struct {
		edit []string
		says string
	}{
		{[]string{"struct Vec {", "struct alignas(16) Vec {", check, "static int check() { return (uintptr_t)vec % alignof(Vec); }"}, "the layout of Vec changed"},
		{[]string{"BUSY, GONE", "BUSY, LOST, GONE"}, "GONE was 2 and is 3 now"},
		{[]string{"{ int limit; }", "{ mutable int limit; }", bump, "static int bump() { return ++config.limit; }"}, "config was a constant in the program, and is a variable now"},
		{[]string{"static constexpr int table", "static inline int table", bump, "static int bump() { return ++Shared::table[0]; }"}, "table"},
		{[]string{"static int hits", "static thread_local int hits", bump, "static int bump() { return ++hits; }"}, "hits was a variable in the program, and is thread-local now"},
		{[]string{"static thread_local int depth", "static int depth", bump, "static int bump() { return ++depth; }"}, "depth was thread-local in the program, and is a variable now"},
		{[]string{"call(int n)", "call(double n)", "(*held)(int)", "(*held)(double)"}, "the type of held changed"},
	} {
		if said := a.edit("main.cpp", c.edit...); !strings.Contains(said, "not patched") || !strings.Contains(said, c.says) {
			t.Errorf("%q: hcc said %q, want %q", c.edit[1], said, c.says)
		}
		a.want(a.next(), "check", "0", "bump", "0", "gone", "1", "limit", "6", "hits", "40", "depth", "50", "sum", "3", "called", "8")
		var back []string
		for i := len(c.edit) - 2; i >= 0; i -= 2 {
			back = append(back, c.edit[i+1], c.edit[i])
		}
		a.edit("main.cpp", back...)
	}
	a.patched(a.edit("main.cpp", bump, "static int bump() { return depth == 50 ? depth = 7 : depth; }"), "bump()")
	a.next()
	a.want(a.next(), "bump", "7", "depth", "7")
}
