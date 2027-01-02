package obj

import (
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

// The names of statics don't say how many blocks come before them, and Raw is what a PDB
// calls them.
func TestWindowsNames(t *testing.T) {
	const old = `
static int twice(int n) { static int calls = 1; calls++; return 2 * n; }
static int twice(double n) { static int calls = 2; calls++; return (int)n; }
int f(int k) {
	if (k) { static int n = 1; n++; return n; }
	{ static int n = 2; n--; return n + twice(k) + twice(1.0); }
}
`
	const more = `
static int twice(int n) { if (n > 7) { n++; } static int calls = 1; calls++; return 2 * n; }
static int twice(double n) { static int calls = 2; calls++; return (int)n; }
int f(int k) {
	for (int i = 0; i < 3; i++) { if (i == 2) { k++; } }
	if (k) { static int n = 1; n++; return n; }
	{ static int n = 2; n--; return n + twice(k) + twice(1.0); }
}
`
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		for _, text := range []string{old, more} {
			f, err := Open(compile("a.cpp", text))
			if err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]string{
				"?twice@@YAHH@Z": "twice", "?twice@@YAHN@Z": "twice#2",
				"?calls@?*??twice@@YAHH@Z@4HA": "twice::calls", "?calls@?*??twice@@YAHN@Z@4HA": "twice::calls#2",
				"?n@?*??f@@YAHH@Z@4HA": "f::n", "?n@?*??f@@YAHH@Z@4HA#2": "f::n#2",
			} {
				s := f.Defs[name]
				if s == nil {
					t.Errorf("no %s", name)
				} else if s.Raw != want {
					t.Errorf("%s is %q in the program, want %q", name, s.Raw, want)
				}
			}
			if s := f.Defs["?n@?*??f@@YAHH@Z@4HA"]; s != nil && s.Atom.Data[s.Off] != 1 {
				t.Errorf("the first n begins with %d", s.Atom.Data[s.Off])
			}
		}
	})
}
