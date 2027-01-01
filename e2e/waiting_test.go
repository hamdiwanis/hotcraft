package e2e

import (
	"maps"
	"os"
	"strings"
	"testing"
	"time"
)

// A coroutine that waits ends with the code it began with, and one that begins
// after the save has the new code.
func TestWaitingCoroutines(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"-O0", "-O2"} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "waiting", func(string) []string { return []string{"-std=c++20", "-g", l} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			first := a.next()
			want := state{"old": "1000", "new": "2000", "member": "19", "lambda": "7", "inside": "500", "sum": "13", "bad": "0", "olds": "20", "pid": first["pid"]}
			check := func(name string) {
				t.Helper()
				var now state
				a.poll(name, func() bool { now = a.next(); return now.num("waiting") == 100 && now["sum"] == want["sum"] })
				for k, v := range want {
					if now[k] != v {
						t.Errorf("%s: %s=%s, want %s", name, k, now[k], v)
					}
				}
				n := now.num("tick")
				if deep := 10 * (50 + n/2*(1-n%2*2)); now.num("deep") != deep && want["deep"] == "" {
					t.Errorf("%s: deep=%s in tick %d, want %d", name, now["deep"], n, deep)
				}
				if now.num("caught") != n-99 {
					t.Errorf("%s: %s caught in tick %d", name, now["caught"], n)
				}
			}
			check("no edit")
			var all []string
			for _, c := range []struct{ name, begun, old, new, key, value string }{
				{"a value", "count(int)", "i++) co_yield shown(from + i);", "i++) co_yield shown(from + i + 5);", "new", "2005"},
				{"other variables", "count(int)", "int i = 0;; i++) co_yield shown(from + i + 5);", "long i = 0, by = from * 2;; i++, by++) co_yield shown(by + i - 1);", "new", "3999"},
				{"another place to wait", "count(int)", "Mark m;\n\tfor (long", "co_yield 77;\n\tMark m, more;\n\tfor (long", "new", "77"},
				{"a member with parameters to destroy", "times(", "co_yield by * *n +", "co_yield 2 * by * *n +", "member", "34"},
				{"a lambda", "closure(", "co_yield by * i;", "co_yield by * i + 1;", "lambda", "8"},
				{"one that throws", "fails(int)", "i++) co_yield i;", "i++) { Mark more; co_yield i; }", "", ""},
				{"one in the frame of another", "steps(int)", "co_yield shown(from + i);\n", "co_yield shown(from + i + 1);\n", "inside", "510"},
				{"one that another waits for", "leaf(int)", "co_return x + 1;", "co_return x + 2;", "sum", "17"},
				{"one that waits for others", "sum(", "co_return all +", "Mark more;\n\tco_return 2 * all +", "sum", "31"},
			} {
				said := a.edit("main.cpp", c.old, c.new)
				a.patched(said, "*")
				if !strings.Contains(said, "hcc ! coroutines that began before go on in their old code until they end: ") || !strings.Contains(said, c.begun) {
					t.Errorf("%s: %s", c.name, said)
				}
				if c.key != "" {
					want[c.key] = c.value
				}
				check(c.name)
				if l == "-O0" || c.begun != "leaf(int)" {
					all = append([]string{c.new, c.old}, all...)
				}
			}
			more := a.next().num("tick") + 120
			a.poll("the last ones of the old code to end", func() bool { return a.next().num("tick") > more })
			check("later")

			if said := a.edit("main.cpp", "int v = 0;\n\t\tGen", "int v = 0, w = 0;\n\t\tGen"); !strings.Contains(said, "not patched") || !strings.Contains(said, "the layout of ") {
				t.Errorf("another promise type: %s", said)
			}
			a.edit("main.cpp", "int v = 0, w = 0;", "int v = 0;")
			// Optimised code of sum may be fitted to leaf.
			if said := a.edit("main.cpp", "co_return x + 2;", "co_return x + 3;"); l == "-O0" {
				a.patched(said, "leaf(int)")
			} else if !strings.Contains(said, "not patched") || !strings.Contains(said, "a coroutine that began in the old code of sum(") {
				t.Errorf("a function that old code calls: %s", said)
			}
			a.edit("main.cpp", "co_return x + 3;", "co_return x + 2;")
			if l != "-O0" {
				a.notSwitched("deoptimize", "main.cpp", "is a coroutine")
			}
			check("refused ones")

			a.patched(a.edit("main.cpp", all...), "*")
			maps.Copy(want, state{"new": "2000", "member": "19", "lambda": "7", "inside": "500", "sum": "13"})
			if l != "-O0" {
				want["sum"] = "17"
			}
			check("all undone")

			a.patched(a.edit("main.cpp", "i++) co_yield shown(from + i);", "i++) co_yield shown(from + i + 5);", "co_yield by * i;", "co_yield by * i + 1;"), "*")
			want["new"], want["lambda"] = "2005", "8"
			check("two at once")
			want["pid"] = a.restartAlong(a.next())["pid"]
			want["old"], want["olds"] = "1005", "21"
			check("after a restart")
		})
	}
}

// No other code can go on with a coroutine, so a loop in one isn't moved.
func TestCoroutineLoop(t *testing.T) {
	t.Parallel()
	a := buildWith(t, "endless", func(string) []string { return []string{"-std=c++20", "-g", "-O0", "-pthread"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "step", "1", "bad", "0")
	said := a.edit("main.cpp", "int by = 1;", "long more[4] = {7, 7, 7, 7};\n\tint by = 1;", "step = by;", "step = by + more[0];")
	a.patched(said, "run()")
	if !strings.Contains(said, "until they end: run()") {
		t.Errorf("no warning: %s", said)
	}
	time.Sleep(4 * time.Second)
	a.want(a.next(), "step", "1", "bad", "0")
	for _, n := range a.snapshot(&a.notes) {
		if strings.Contains(n, "goes on in the new code") || strings.Contains(n, "moved the running") {
			t.Errorf("moved: %s", n)
		}
	}
}
