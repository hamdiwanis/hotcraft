package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// borrows are the linker's options for a library that uses what the program has.
func borrows() []string {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return []string{"-undefined", "dynamic_lookup"}
}

func startLate(t *testing.T, loaded bool) *app {
	t.Helper()
	var exports []string
	if runtime.GOOS != "darwin" {
		exports = []string{"-rdynamic"}
	}
	a := buildTargets(t, "late", nil,
		target{library("part"), []string{"f.cpp", "g.cpp", "limits.cpp"}, []string{"-fPIC"}, borrows()},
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

// The program loads a library that was built before one of its sources got another name.
func TestSourceRenamedBeforeLoad(t *testing.T) {
	t.Parallel()
	for _, edited := range []bool{false, true} {
		t.Run(map[bool]string{false: "as it was", true: "edited"}[edited], func(t *testing.T) {
			t.Parallel()
			a := startLate(t, false)
			a.hears(func() {
				if a.renames("g.cpp", "new.cpp"); edited {
					a.write("new.cpp", "int g() { return 3; }\n")
				}
			})
			from := len(a.snapshot(&a.log))
			a.touch("load")
			a.poll("the library", func() bool { return a.next()["loaded"] == "1" })
			if edited {
				a.waitLogFrom(from, "g() is in new.cpp now, and only a build can add a file to a library")
				return
			}
			a.patched(a.edit("f.cpp", "host() +", "host() + 1000000 +"), "f")
		})
	}
}

// A file that only has data gets another name.
func TestDataFileRenamed(t *testing.T) {
	t.Parallel()
	a := startLate(t, true)
	contains(t, a.hears(func() {
		a.renames("limits.cpp", "new.cpp")
		a.write("new.cpp", "extern const int limits[2] = {1, 7};\n")
	}), "a restart is needed", "limits is in new.cpp now, and only a build can add a file to a library")
}
