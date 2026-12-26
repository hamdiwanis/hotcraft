package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

const secondNamesMain = `#include <stdio.h>
#include <unistd.h>
int probe(); int other();
int main() { for (long tick = 1;; tick++) { printf("tick=%ld probe=%d other=%d\n", tick, probe(), other()); fflush(stdout); usleep(20000); } }
`

// A compiler or a source can give a function several names. None of them may
// lead to code that isn't live any more.
func TestSecondNames(t *testing.T) {
	t.Parallel()
	const (
		one     = "int probe() { return 1; }\n"
		two     = "int other() { return 1; }\n"
		calls   = "int f(int);\nint probe() { return f(1); }\nint f(int x) { return x * 3 + 100; }\n"
		local   = "static int f(int);\nint probe() { return f(1); }\nstatic int f(int x) { return x + 7; }\n"
		unnamed = "namespace { int f(int); }\nint probe() { return f(1); }\nnamespace { int f(int x) { return x + 7; } }\n"
		class   = "struct S { int n; S(int); };\nS::S(int x) : n(x * 3 + 100) {}\nint probe() { return S(1).n; }\n"
		both    = "extern \"C\" { int f() { return 3; } int g() __attribute__((alias(\"f\"))); }\nint probe() { return f() * 10 + g(); }\n"
		only    = "extern \"C\" int f() { return 4; }\nint probe() { return f(); }\n"
		vars    = "extern \"C\" { int x = 3; extern int y __attribute__((alias(\"x\"))); }\nint probe() { return x * 10 + y; }\n"
		calledG = "extern \"C\" int g();\nint other() { return g(); }\n"
		apart   = "stands for something else now (an alias)"
	)
	with := func(s string, pairs ...string) string { return strings.NewReplacer(pairs...).Replace(s) }
	four := with(both, "return 3", "return 4")
	type step struct{ one, two, want string } // what probe and other return, or why the save is refused
	for _, c := range []struct {
		name  string
		steps []step
	}{
		{"static and back", []step{{one, two, "1 1"}, {calls, two, "103 1"}, {local, two, "8 1"}, {calls, two, "103 1"}, {with(calls, "* 3", "* 4"), two, "104 1"}}},
		{"static, gone and back", []step{{one, two, "1 1"}, {calls, two, "103 1"}, {local, two, "8 1"}, {one, two, "1 1"}, {calls, two, "103 1"}}},
		{"static and back for another file", []step{{one, two, "1 1"}, {calls, two, "103 1"}, {local, two, "8 1"}, {calls, "int f(int);\nint other() { return f(2); }\n", "103 106"}}},
		{"static from the start", []step{{calls, two, "103 1"}, {local, two, "8 1"}, {calls, two, "103 1"}}},
		{"unnamed namespace", []step{{one, two, "1 1"}, {calls, two, "103 1"}, {unnamed, two, "8 1"}, {calls, two, "103 1"}}},
		{"static in another file", []step{{one, two, "1 1"}, {calls, two, "103 1"}, {"int f(int);\nint probe() { return f(1); }\n", two + "int f(int x) { return x + 7; }\n", "8 1"}, {calls, "static int f(int x) { return x + 7; }\nint other() { return f(1); }\n", "103 8"}}},
		{"constructor", []step{{one, two, "1 1"}, {class, two, "103 1"}, {with(class, "* 3 + 100", "+ 7"), two, "8 1"}, {with(class, "struct", "namespace { struct", "S::S(int x) : n(x * 3 + 100) {}", "S::S(int x) : n(x + 9) {} }"), two, "10 1"}, {class, two, "103 1"}}},
		{"alias", []step{{one, two, "1 1"}, {both, two, "33 1"}, {four, two, "44 1"}, {only, two, "4 1"}, {with(only, "\nint probe() { return f(); }", " extern \"C\" int g() { return 3; }\nint probe() { return f() * 10 + g(); }"), two, apart}, {four, two, "44 1"}}},
		{"alias from the start", []step{{both, two, "33 1"}, {four, two, "44 1"}, {only, two, "4 1"}, {with(only, "\nint probe() { return f(); }", " extern \"C\" int g() { return 3; }\nint probe() { return f() * 10 + g(); }"), two, apart}}},
		{"alias, both gone", []step{{both, two, "33 1"}, {four, two, "44 1"}, {one, two, "1 1"}, {only, two, "4 1"}, {four, two, "44 1"}}},
		{"new alias", []step{{with(only, "4", "3"), two, "3 1"}, {both, calledG, "33 3"}, {four, calledG, "44 4"}}},
		{"variable", []step{{vars, two, "33 1"}, {"extern \"C\" int x = 3;\nint probe() { return x; }\n", two, "3 1"}, {"extern \"C\" { int x = 3; int y = 3; }\nint probe() { y = 5; return x * 10 + y; }\n", two, apart}}},
		{"new name of a variable", []step{{"extern \"C\" int x = 3;\nint probe() { return ++x; }\n", two, ""}, {with(vars, "return x * 10 + y", "return y = 7"), "extern \"C\" int y;\nint other() { return y; }\n", "7 7"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if runtime.GOOS == "darwin" && (strings.Contains(c.name, "alias") || strings.Contains(c.name, "variable")) {
				t.Skip("Mach-O has no aliases")
			}
			was := c.steps[0]
			a := buildFiles(t, map[string]string{"main.cpp": secondNamesMain, "one.cpp": was.one, "two.cpp": was.two}, func(string) []string { return []string{"-g", "-O0"} })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			for i, s := range c.steps[1:] {
				files := map[string]string{}
				if s.one != was.one {
					files["one.cpp"] = s.one
				}
				if s.two != was.two {
					files["two.cpp"] = s.two
				}
				said := a.both(files)
				was = s
				if s.want == apart {
					a.refused(said, apart)
					continue
				}
				if a.blind(said) {
					return
				}
				st := a.next()
				if got := st["probe"] + " " + st["other"]; got != s.want {
					t.Fatalf("save %d: %s, want %s: %s", i+1, got, s.want, said)
				}
			}
		})
	}
}
