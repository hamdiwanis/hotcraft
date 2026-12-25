package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestShare(t *testing.T) {
	im := &Image{}
	im.units = []unit{{path: "/p/a.c", syms: map[string]Sym{"f": {Addr: 8, Func: true}}}, {path: "/p/b.c", syms: map[string]Sym{"f": {Addr: 8, Func: true}, "g": {Addr: 16, Func: true}}}}
	im.Globals = map[string]Sym{"g": {Addr: 16, Func: true}, "table": {Addr: 8}}
	im.share()
	if got := im.units[0].syms["f"].Also; !slices.Equal(got, []string{"f in b.c"}) {
		t.Errorf("%q", got)
	}
	if got := im.Globals["g"].Also; len(got) > 0 {
		t.Errorf("%q", got)
	}
	if runtime.GOOS == "linux" { // macOS has no aliases
		testAliases(t)
	}
}

// testAliases has two names for one function in the source, which looks the
// same in the program.
func testAliases(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"a.c": "int one(void) { return 1; }\nint two(void) __attribute__((alias(\"one\")));\nstatic int same(void) { return 2; }\nstatic int other(void) __attribute__((alias(\"same\")));\nint alone(void) { return same() + other(); }\n",
		"b.c": "int alone(void);\nint main(void) { return alone(); }\n",
	}
	args := []string{"-o", filepath.Join(dir, "app")}
	for n, text := range files {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		args = append(args, p)
	}
	if b, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	im, err := Open(filepath.Join(dir, "app"))
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]Sym{}
	for n, y := range im.Globals {
		all[n] = y
	}
	for _, u := range im.units {
		for n, y := range u.syms {
			all[n] = y
		}
	}
	for n, want := range map[string]string{"one": "two", "two": "one", "same": "other", "other": "same", "alone": "", "main": ""} {
		if got := all[n].Also; strings.Join(got, " ") != want {
			t.Errorf("%s: %q, want %q", n, got, want)
		}
	}
}
