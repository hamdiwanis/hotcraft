package e2e

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Loops that never end call functions, and each edit breaks something that a
// compiler can find out about one of those. In the same file, the old loop may
// rely on it. From another file, which isn't compiled again, it can't.
func TestFacts(t *testing.T) {
	t.Parallel()
	refused := regexp.MustCompile(`_loop\(std::atomic<int>&\) (is running|has a loop at its very start)`)
	facts := []struct{ name, old, new, key, after string }{
		{"no effects", "return x * x;", "return ++effects % 2 ? 100 : 200;", "computes", "300"},
		{"which variables it writes", "other += x;", "other += x, watched += x;", "writes", "1"},
		{"no exceptions", "{ return x; }", "{\n\tif (x) throw 77;\n\treturn x;\n}", "quiet", "77"},
		{"no return", "throw x + 1;", "if (x > 1) throw x + 1;", "fails", "77"},
		{"registers it leaves alone", "{ return x + 2; }", strings.NewReplacer("last =", "other =", "x + 2", "x + 3").Replace(clobbers), "spares", "111114"},
		{"the parts of an argument it uses", "b.a[1]", "b.a[2]", "part", "3"},
		{"an argument that is always the same", "return argument(x, 3);", "return argument(x, x + 3);", "user", "6"},
		{"a result that is always the same", "return 5;", "return 6;", "fixed", "12"},
		{"a pointer it doesn't keep", "*p += 1;", "*p += 1, saved = p;", "looks", "1"},
	}
	for _, l := range []string{"-O2", "-Os"} {
		for _, where := range []string{"the same file", "another file"} {
			t.Run(l+"/"+where, func(t *testing.T) {
				t.Parallel()
				options := []string{"-g", l}
				if where == "another file" {
					options = append(options, "-DFAR")
				}
				a := buildWith(t, "facts", func(string) []string { return options })
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				a.shows("looks", "0")
				relied := 0
				for _, f := range facts {
					before := a.next()
					hints := len(a.snapshot(&a.notes))
					said := a.edit("callees.cpp", f.old, f.new)
					t.Logf("%s: %s", f.name, said)
					patched, loop := strings.HasPrefix(said, "hcc ✓ patched"), f.key+"_loop(std::atomic<int>&)"
					switch {
					case patched && !strings.Contains(said, loop):
						a.shows(f.key, f.after)
					case where == "another file":
						t.Errorf("%s: %s", f.name, said)
					case a.blind(said) || a.signals():
						t.Skip("hotcraft can't look at the program's stacks here")
					case patched:
						a.poll("the hint about "+loop, func() bool {
							return strings.Contains(strings.Join(a.snapshot(&a.notes)[hints:], "\n"), loop)
						})
						fallthrough
					case refused.MatchString(said):
						relied++
						a.next()
						a.want(a.next(), f.key, before[f.key])
						a.edit("callees.cpp", f.new, f.old)
					default:
						t.Errorf("%s: %s", f.name, said)
						a.edit("callees.cpp", f.new, f.old)
					}
					for k, v := range a.next() {
						if k != "tick" && k != f.key && v != before[k] {
							t.Errorf("%s: %s is %s, and was %s", f.name, k, v, before[k])
						}
					}
				}
				if where == "the same file" && relied < 5 {
					t.Errorf("only %d loops relied on something", relied)
				}
			})
		}
	}
}
