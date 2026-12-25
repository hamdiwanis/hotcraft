package e2e

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// A suspended coroutine goes on with the variables that its old code left.
func TestCoroutines(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"-O0", "-O2"} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "coroutine", func(string) []string { return []string{"-std=c++20", "-g", l} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			works := a.changes([]change{
				{"a function", "main.cpp", "return 1;", "return 2;", is("tag", "2")},
				{"a function that the coroutine calls", "main.cpp", "return x;", "return x * 1000;", func(s state) bool { return s.num("counter") == s.num("tick")*1000 }},
			})
			if works != 2 && l == "-O0" {
				t.Errorf("only %d of 2 changes work", works)
			}
			for _, c := range [][]string{
				{"int n = 0;", "int n = 0, by = getpid() > 0;", "n = step(n);", "n = step(n) * by;"},
				{"co_yield shown(n);", "co_yield shown(n);\n\t\tco_yield -n;"},
			} {
				before := a.next()
				if said := a.edit("main.cpp", c...); !strings.HasPrefix(said, "hcc ↻") {
					t.Errorf("not refused: %s", said)
				}
				back := slices.Clone(c)
				for i := 0; i < len(back); i += 2 {
					back[i], back[i+1] = back[i+1], back[i]
				}
				a.edit("main.cpp", back...)
				if now := a.next(); now["pid"] != before["pid"] || now.num("counter")-before.num("counter") != now.num("tick")-before.num("tick") {
					t.Errorf("%v, and before %v", now, before)
				}
			}
			if l != "-O0" {
				a.notSwitched("deoptimize", "main.cpp", "is a coroutine")
			}
		})
	}
}
