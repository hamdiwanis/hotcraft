package e2e

import (
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// apples gives std::atomic the name that it has on Linux.
var apples = strings.NewReplacer("std::__1::", "std::")

// Loops that never end call functions, and each edit breaks something that a
// compiler can find out about one of those. In the same file, the old loop may
// rely on it. From another file, which isn't compiled again, it can't. The last
// two edit the loop's own file, or a header that both files have.
func TestFacts(t *testing.T) {
	t.Parallel()
	refused := regexp.MustCompile(`_loop\(std::atomic<int>&\) (is running|has a loop at its very start)`)
	if runtime.GOARCH == "arm64" { // gcc's main has the same call with other registers then
		refused = regexp.MustCompile(refused.String() + `|^an argument that is always the same: .*\n.* the change is also in main\(\), which is running`)
	}
	facts := []struct{ name, old, new, key, after, file string }{
		{"no effects", "return x * x;", "return ++effects % 2 ? 100 : 200;", "computes", "300", "callees.cpp"},
		{"which variables it writes", "other += x;", "other += x, watched += x;", "writes", "1", "callees.cpp"},
		{"no exceptions", "{ return x; }", "{\n\tif (x) throw 77;\n\treturn x;\n}", "quiet", "77", "callees.cpp"},
		{"no return", "throw x + 1;", "if (x > 1) throw x + 1;", "fails", "77", "callees.cpp"},
		{"registers it leaves alone", "{ return x + 2; }", strings.NewReplacer("last =", "other =", "x + 2", "x + 3").Replace(clobbers), "spares", "111114", "callees.cpp"},
		{"vector registers it leaves alone", "return x + 6;", "double d = x;\n\tFour a = {d, d + 1, d + 2, d + 3};\n\ta += a;\n\treturn a[0] + a[1] + a[2] + a[3];", "vectors", "40", "callees.cpp"},
		{"the parts of an argument it uses", "b.a[1]", "b.a[2]", "part", "3", "callees.cpp"},
		{"an argument that is always the same", "return argument(x, 3);", "return argument(x, x + 3);", "user", "6", "callees.cpp"},
		{"a result that is always the same", "return 5;", "return 6;", "fixed", "12", "callees.cpp"},
		{"a pointer it doesn't keep", "*p += 1;", "*p += 1, saved = p;", "looks", "1", "callees.cpp"},
		{"no exceptions, in two files", "\tseen = x;", "\tseen = x;\n\tif (x) throw 78;", "both", "", "facts.h"},
		{"a result that a const function gives", "leaf(x) * 2", "leaf(x) * 3", "chain", "13", "loops.cpp"},
	}
	levels := []string{"-O2", "-Os"}
	if cpu, _ := os.ReadFile("/proc/cpuinfo"); strings.Contains(string(cpu), " avx2 ") {
		levels = append(levels, "-O2 -march=x86-64-v3")
	}
	for _, l := range levels {
		for _, where := range []string{"the same file", "another file", "a library", "the program"} {
			if where != "the same file" && strings.Contains(l, " ") {
				continue
			}
			t.Run(l+"/"+where, func(t *testing.T) {
				t.Parallel()
				a := buildFacts(t, l, where)
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				a.shows("looks", "0")
				relied := 0
				unchanged := func(is, was state, but string) {
					t.Helper()
					for k, v := range is {
						if k != "tick" && k != but && v != was[k] {
							t.Errorf("%s is %s, and was %s", k, v, was[k])
						}
					}
				}
				for _, f := range facts {
					before := a.next()
					hints, also := len(a.snapshot(&a.notes)), ""
					said := apples.Replace(a.edit(f.file, f.old, f.new))
					t.Logf("%s: %s", f.name, said)
					patched, loop := strings.HasPrefix(said, "hcc ✓ patched"), f.key+"_loop(std::atomic<int>&)"
					switch {
					case patched && f.after != "" && !strings.Contains(said, loop):
						a.shows(f.key, f.after)
					case where != "the same file" && f.file == "callees.cpp":
						t.Errorf("%s: %s", f.name, said)
					case a.blind(said) || a.signals() && !patched:
						t.Skip("hotcraft can't look at the program's stacks here")
					case patched:
						a.poll("the hint about "+loop, func() bool {
							return strings.Contains(apples.Replace(strings.Join(a.snapshot(&a.notes)[hints:], "\n")), loop)
						})
						if f.file == "facts.h" && where != "the same file" {
							a.shows("beside", "79") // the old loop has its own copy of the callee
							also = "beside"
						}
						fallthrough
					case refused.MatchString(f.name + ": " + said):
						relied++
						a.next()
						unchanged(a.next(), before, also)
						a.edit(f.file, f.new, f.old)
					default:
						t.Errorf("%s: %s", f.name, said)
						a.edit(f.file, f.new, f.old)
					}
					unchanged(a.next(), before, f.key)
				}
				if where == "the same file" && relied < 5 {
					t.Errorf("only %d loops relied on something", relied)
				}
			})
		}
	}
}

// buildFacts puts the functions that the loops call where it says.
func buildFacts(t *testing.T, level, where string) *app {
	t.Helper()
	far := append(strings.Fields(level), "-DFAR")
	switch where {
	case "a library":
		return buildTargets(t, "facts", far,
			target{library("callees"), []string{"callees.cpp"}, []string{"-fPIC"}, nil},
			target{"app", []string{"loops.cpp"}, nil, []string{"-lcallees"}})
	case "the program":
		var later []string
		if runtime.GOOS == "darwin" {
			later = []string{"-undefined", "dynamic_lookup"}
		}
		return buildTargets(t, "facts", append(far, "-DCALLEES_IN_PROGRAM"),
			target{library("loops"), []string{"loops.cpp"}, []string{"-fPIC"}, later},
			target{"app", []string{"callees.cpp"}, nil, []string{"-lloops"}})
	case "the same file":
		far = far[:len(far)-1]
	}
	return buildWith(t, "facts", func(string) []string { return append([]string{"-g"}, far...) })
}
