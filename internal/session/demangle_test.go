package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDemangleAsksOnce(t *testing.T) {
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	script := "#!/bin/sh\nwhile read -r l; do echo \"$l\" >> '" + asked + "'; echo \"readable $l\"; done\n"
	if err := os.WriteFile(filepath.Join(dir, "c++filt"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	first, second := []string{"_Z9asks_oncev"}, []string{"_Z9asks_oncev", "_Z6secondv"}
	one := demangle(first)
	two := demangle(second)
	if again := demangle(second); !slices.Equal(again, two) || one[0] != two[0] || !strings.Contains(two[1], "readable") || !strings.Contains(two[1], "second") {
		t.Errorf("%q, %q, %q", one, two, again)
	}
	b, err := os.ReadFile(asked)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "\n"); n != 2 {
		t.Errorf("asked for %d names, want 2:\n%s", n, b)
	}
}
