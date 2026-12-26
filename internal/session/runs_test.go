package session

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// A save runs the compiler once. A script can hide that it takes a .c file for
// C++, and then hcc learns that from the first object file.
func TestCompilerRuns(t *testing.T) {
	t.Parallel()
	cc, cxx := cmp.Or(os.Getenv("CC"), "cc"), cmp.Or(os.Getenv("CXX"), "c++")
	hidden := 2
	if clang, _ := (&Session{}).isClang(t.Context(), &compdb.Entry{Source: "a.c", Args: []string{cxx}}); clang {
		hidden = 1
	}
	for _, c := range []struct {
		compiler, source string
		first            int
	}{{cc, "a.c", 1}, {cxx, "a.cpp", 1}, {cxx, "a.c", hidden}} {
		dir := t.TempDir()
		src, script, runs := filepath.Join(dir, c.source), filepath.Join(dir, "mycc"), filepath.Join(dir, "runs")
		if err := os.WriteFile(script, fmt.Appendf(nil, "#!/bin/sh\necho \"$*\" >> %s\nexec %s \"$@\"\n", runs, c.compiler), 0o755); err != nil {
			t.Fatal(err)
		}
		s := &Session{tmp: t.TempDir()}
		u := &unit{Entry: compdb.Entry{Dir: dir, Source: src, Args: []string{script, "-g", "-Wall", "-c", c.source}}}
		for i, want := range []int{c.first, 1, 1} {
			write(t, src, fmt.Sprintf("int f(void) { return %d; }\n", i))
			if _, err := s.compileWith(t.Context(), u, nil, "", ""); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(runs)
			os.Remove(runs)
			if got := strings.Count(string(b), " -c "); got != want {
				t.Errorf("%s as %s: save %d ran it %d times, want %d:\n%s", c.compiler, c.source, i+1, got, want, b)
			}
			if asked := strings.Count(string(b), "\n") - want; asked > 0 && i > 0 {
				t.Errorf("%s as %s: save %d asked %d times more:\n%s", c.compiler, c.source, i+1, asked, b)
			}
		}
	}
}
