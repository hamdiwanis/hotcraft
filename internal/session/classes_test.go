package session

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/layout"
)

// Constructors or virtual functions of a class are in another file, where the
// compiler would describe the class.
func TestClassesOfOtherFiles(t *testing.T) {
	compilers := []string{cmp.Or(os.Getenv("CXX"), "c++")}
	if _, err := exec.LookPath("clang++"); err == nil {
		compilers = append(compilers, "clang++")
	}
	for _, cxx := range compilers {
		for _, class := range []string{
			"struct S { int a, b; S(); S(int); };",
			"struct S { int a, b; virtual void key(); };",
			"template <class> struct T { int a, b; T(); }; extern template struct T<int>; using S = T<int>;",
			"struct B { int a, b; B(); virtual ~B(); }; struct S : B { S(); };",
		} {
			for _, options := range []string{"-O0", "-O2"} {
				dir := t.TempDir()
				src := filepath.Join(dir, "a.cpp")
				s := &Session{tmp: t.TempDir()}
				u := &unit{Entry: compdb.Entry{Dir: dir, Source: src, Args: []string{cxx, "-std=c++17", options, "-Wall", "-Werror", "-c", "a.cpp"}}}
				read := func(class string) layout.Types {
					t.Helper()
					write(t, src, class+"\nvoid *p;\nint f() { return ((S *)p)->a; }\n")
					c, err := s.compileWith(t.Context(), u, nil, "", "")
					if err != nil {
						t.Fatal(err)
					}
					return c.types
				}
				was := read(class)
				if got := layout.Changed(was, read(strings.Replace(class, "a, b", "b, a", 1))); !slices.ContainsFunc(got, func(n string) bool { return strings.Contains("S B T<int>", n) }) {
					t.Errorf("%s %s: %s: %q changed", cxx, options, class, got)
				}
			}
		}
	}
}
