package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

const clobbers = `{
	int a = x * 3, b = x * 5, c = x * 7, d = x * 11, e = x * 13, f = x * 17, g = x * 19, h = x * 23, k = x * 29;
	for (int i = 0; i < x; i++) { a += b ^ i; b += c; c += d ^ a; d += e; e += f ^ b; f += g; g += h ^ c; h += k; k += a; }
	last = a + b + c + d + e + f + g + h + k;
	return x + 2;
}`

// Changes leaf and stays, which calls it: old code of one doesn't fit new code
// of the other.
var both = []string{"{ return x * 3 + 1; }", clobbers, "return leaf(x) + r;", "return leaf(x) + (r > 6 ? -100 : r);"}

// An optimising compiler lets a function know things about the ones it calls.
// Each change breaks one of them.
func TestContracts(t *testing.T) {
	t.Parallel()
	changes := []change{
		{"registers that a function leaves alone", "work.cpp", "{ return x * 3 + 1; }", clobbers, is("keeps", "43213")},
		{"a constant argument", "work.cpp", "scaled(x, 3) + scaled(x + 1, 3)", "scaled(x, 4) + scaled(x + 1, 4)", is("scaled", "47")},
		{"the range of a result", "work.cpp", "x & 3;", "x & 1023;", is("range", "1000")},
		{"a function without effects", "work.cpp", "return x * x;", "return x * x + (last++ & 0) + 1000;", is("pure", "2098")},
		{"a function that never returns", "work.cpp", `if (x > 0) throw std::runtime_error("fails");`, "if (x > 0) return;", is("fails", "-1")},
		{"the parts of a struct", "work.cpp", "b.a[1] + b.a[4]", "b.a[2] + b.a[5]", is("part", "9")},
		{"a recursive function", "work.cpp", "deep(n - 1, m) + m", "deep(n - 1, m) + m * 2", is("deep", "20")},
		{"a jump table", "work.cpp", "14 + limit", "15 + limit", is("choice", "12,22,77")},
		{"a function that is a loop", "work.cpp", "s += n * n", "s += n * n * n", is("loops", "36")},
		{"a static function with a pointer to it", "work.cpp", "return x + 5;", "return x + 50;", is("called", "51")},
		{"a lambda that the program holds", "work.cpp", "return base + x;", "return base + x + 1000;", is("callback", "1606")},
		{"a virtual function", "work.cpp", "return w * h;", "return w * h + 1;", is("area", "21")},
		{"floating-point numbers", "work.cpp", "* 0.5", "* 0.25", is("mean", "0.75")},
		{"a variable with two values", "work.cpp", "seen = 1;", "seen = 2;", is("seen", "2")},
		{"one of two equal functions", "more.cpp", "same_a(int x) { return x * 31 + 7", "same_a(int x) { return x * 31 + 8", is("same", "70/69")},
		{"a small function", "more.cpp", "return 1;", "return 100;", is("small", "100/0")},
		{"a tiny function", "more.cpp", "return 0;", "return 5;", is("small", "1/5")},
		{"an inline function in a header", "work.h", "x < 100 ? x : 100", "x < 10 ? x : 100", is("percent", "100/100")},
		{"a static function in a header", "work.h", "clamp(x) * 1", "clamp(x) * 2", is("percent", "100/100")},
	}
	for _, l := range levels {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			a := buildWith(t, "opt", func(string) []string { return []string{"-g", l} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			works := a.changes(changes)
			t.Logf("%d of %d work", works, len(changes))
			if works < len(changes)/2 && !a.blind(strings.Join(a.snapshot(&a.log), "\n")) {
				t.Errorf("only %d of %d changes work", works, len(changes))
			}

			// The compiler may have left out a variable that is only read or only
			// written.
			said := a.edit("work.cpp", "\tcounter++;", "\tif (last != tick - 1) wrong++;\n\tcounter++;")
			if now := a.next(); now["wrong"] != "0" {
				t.Errorf("the variable last began again: %s\n%v", said, now)
			}
			a.edit("work.cpp", "\tif (last != tick - 1) wrong++;\n", "")
			said = a.edit("work.cpp", "last = tick;", "last = tick;\n\tlimit++;")
			if now := a.next(); strings.Contains(said, "✓") != (now.num("limit") > 7 && now.num("choice") != 21) {
				t.Errorf("the variable limit: %s\n%v", said, now)
			}
		})
	}
}

// A function that is running keeps its old code, which may rely on what the
// functions it calls did.
func TestOldCallers(t *testing.T) {
	t.Parallel()
	for _, l := range []string{"-O2", "-Os"} {
		t.Run(l, func(t *testing.T) {
			t.Parallel()
			options := func(string) []string { return []string{"-g", l} }
			t.Run("forever", func(t *testing.T) {
				t.Parallel()
				a := buildWith(t, "opt", options)
				a.start(os.Getenv("HOTCRAFT_FAST"), nil, "busy")
				said := a.edit("work.cpp", "x * by + (x ^ by) % 3;", "x * by + (x ^ by) % 5;", "i % 1000 + 1", "i % 2000 + 1")
				if !a.blind(said) && !strings.Contains(said, "busy() is running, and its old code doesn't go with the new") {
					t.Errorf("not refused: %s", said)
				}
				a.want(a.next(), "wrong", "0", "scaled", "35")

				a.edit("work.cpp", "x * by + (x ^ by) % 5;", "x * by + (x ^ by) % 3;", "i % 2000 + 1", "i % 1000 + 1")
				a.patched(a.edit("work.cpp", "i % 1000 + 1", "i % 3000 + 1"), "busy()")
				a.poll("the hint about busy", func() bool { return len(a.snapshot(&a.notes)) > 0 })
				if a.signals() {
					return
				}
				if said = a.edit("work.cpp", "x * by + (x ^ by) % 3;", "x * by + (x ^ by) % 5;"); !strings.Contains(said, "busy() is running, and its old code doesn't go with the new") {
					t.Errorf("not refused: %s", said)
				}
				a.want(a.next(), "wrong", "0", "scaled", "35")
			})
			t.Run("a result", func(t *testing.T) {
				t.Parallel()
				a := buildWith(t, "opt", options)
				a.start(os.Getenv("HOTCRAFT_FAST"), nil, "holds")
				a.want(a.next(), "held", "15")
				said := a.edit("work.cpp", "x * 7 + 1", "x * 7 + 2")
				switch now := a.next(); {
				case strings.Contains(said, "✓"):
					a.want(now, "held", "16")
				case !a.blind(said) && !strings.Contains(said, "holds(int) is running and may go on with an earlier result of rate(int)"):
					t.Errorf("not refused: %s", said)
				default:
					a.want(now, "held", "15")
				}
			})
			t.Run("often", func(t *testing.T) {
				t.Parallel()
				a := buildWith(t, "opt", options)
				a.start(os.Getenv("HOTCRAFT_FAST"), nil, "often")
				said := a.edit("work.cpp", both...)
				if a.blind(said) {
					a.want(a.next(), "wrong", "0", "keeps", "43214")
					return
				}
				a.patched(said, "leaf", "stays", "*")
				a.want(a.next(), "wrong", "0", "keeps", "43213")
			})
		})
	}
}

// blind reports whether an edit was refused because hotcraft can't look at
// the program's stacks.
func (a *app) blind(said string) bool {
	a.t.Helper()
	is := strings.Contains(said, "can't see which functions are running")
	checkPtrace(a.t, is)
	return is
}

func TestBlind(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the agent can look for itself on macOS")
	}
	t.Parallel()
	a := buildWith(t, "opt", func(string) []string { return []string{"-g", "-O2"} })
	a.env = []string{"HOTCRAFT_PAUSE=signals"}
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, "often")
	said := a.edit("work.cpp", both...)
	if !strings.Contains(said, "↻ not patched") || !strings.Contains(said, "can't see which functions are running") {
		t.Errorf("not refused: %s", said)
	}
	a.want(a.next(), "wrong", "0", "keeps", "43214")
	a.edit("work.cpp", both[1], both[0], both[3], both[2])
	a.patched(a.edit("work.cpp", "mean=%.2f", "mean=%.1f"), "work(int)")
	a.want(a.next(), "mean", "1.5")
}
