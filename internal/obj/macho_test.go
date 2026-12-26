package obj

import (
	"os/exec"
	"strings"
	"testing"
)

func forMac(t *testing.T, ext, text string, flags ...string) *File {
	t.Helper()
	for name, cc := range map[string]string{"CC": "clang", "CXX": "clang++"} {
		path, err := exec.LookPath(cc)
		if err != nil {
			t.Skip("only clang compiles for a Mac")
		}
		t.Setenv(name, path)
	}
	return compile(t, ext, text, append(flags, "-target", "arm64-apple-macos13")...)
}

func TestMachONames(t *testing.T) {
	f := forMac(t, ".c", `
int loop(void) { static int count = 5; return count++; }
int Later(void) { static int size; return size++; }
int walk(void) { static int count = 5; return count++; }
`, "-O0")
	for _, n := range []string{"_loop.count@", "_Later.size@", "_walk.count@", "_loop", "_Later"} {
		found := false
		for d := range f.Defs {
			found = found || strings.HasPrefix(d, n)
		}
		if !found && f.Defs[strings.TrimSuffix(n, "@")] == nil {
			t.Errorf("no %s in %v", n, f.Defs)
		}
	}
}
