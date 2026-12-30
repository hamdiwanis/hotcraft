package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func startLate(t *testing.T, loaded bool) *app {
	t.Helper()
	exports, borrows := []string{"-rdynamic"}, []string(nil)
	if runtime.GOOS == "darwin" {
		exports, borrows = nil, []string{"-undefined", "dynamic_lookup"}
	}
	a := buildTargets(t, "late", nil,
		target{library("part"), []string{"f.cpp", "g.cpp", "limits.cpp"}, []string{"-fPIC"}, borrows},
		target{"app", []string{"main.cpp", "host.cpp", "side.cpp"}, nil, exports})
	if loaded {
		a.touch("load")
	}
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, filepath.Join(a.dir, library("part")), filepath.Join(a.dir, "load"))
	a.next()
	return a
}

// The file with the counter gives it away first, and another one gets it in two saves.
// Meanwhile only another module still calls the function that counts.
func TestCounterMovesInSteps(t *testing.T) {
	t.Parallel()
	const side = "int side() { return 1; }\n"
	for _, c := range []struct{ name, from, to, count, function string }{
		{"called by a library", "host.cpp", "side.cpp", "static int count = 100;\n", "extern \"C\" int host() { return ++count + 1000; }\n"},
		{"called through a pointer", "f.cpp", "g.cpp", "static int count = 100;\n", "extern \"C\" int f() { return ++count + 1000; }\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := startLate(t, true)
			rest := a.text(c.to)
			if c.from == "f.cpp" {
				a.patched(a.hears(func() { a.write("f.cpp", c.count+"extern \"C\" int f() { return ++count; }\n") }), "f")
			}
			a.poll("a higher count", func() bool { return a.next().num("f")%1000 >= 150 })
			a.hears(func() { a.write(c.from, "int nothing() { return 0; }\n") })
			uses := "int uses() { return count; }\n"
			contains(t, a.hears(func() { a.write(c.to, rest+c.count+uses) }), "The variables keep their values")
			a.patched(a.hears(func() { a.write(c.to, rest+c.count+uses+c.function) }), "*")
			if n := a.next().num("f") % 10000; n < 1150 {
				t.Errorf("the count began again: %d", n)
			}
		})
	}
}
