package image

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

const (
	windowsMain = `
struct Hero { int x; short name[4]; };
Hero hero;
int points = 3;
static int hidden = 4;
int other(int n);
static int twice(int n) { static int calls; calls++; return 2 * n; }
extern "C" int main() { return twice(hidden) + other(hero.x) + points; }
`
	windowsOther = `
struct Dot { int a; double b; };
Dot dot = {1, 2};
static int hidden = 5;
int other(int n) { return n + dot.a + hidden; }
`
)

func TestWindows(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		objects := []string{compile("main.cpp", windowsMain), compile("other.cpp", windowsOther)}
		im, err := Open(wincc.Link(t, objects...))
		if err != nil {
			t.Fatal(err)
		}
		for n, want := range map[string]Sym{"main": {Func: true}, "?other@@YAHH@Z": {Func: true}, "?hero@@3UHero@@A": {Size: 12}, "?points@@3HA": {Size: 4}, "?dot@@3UDot@@A": {Size: 16}} {
			y, ok := im.Globals[n]
			if !ok || y.Func != want.Func || y.Size < max(want.Size, 1) {
				t.Errorf("%s is %+v", n, y)
			}
		}
		main := im.Globals["main"]
		if code := im.Code(main.Addr, main.Size); uint64(len(code)) != main.Size || code[len(code)-1] != 0xc3 {
			t.Errorf("the code of main: %x", code)
		}
		hidden := map[uint64]bool{}
		for file, locals := range map[string][]string{"main.cpp": {"hidden", "twice", "twice::calls"}, "other.cpp": {"hidden"}} {
			units, _ := im.Find(filepath.Join(filepath.Dir(objects[map[string]int{"main.cpp": 0, "other.cpp": 1}[file]]), file))
			if len(units) != 1 {
				t.Errorf("%s has units %v: %q", file, units, im.paths())
				continue
			}
			for _, n := range locals {
				y, ok := im.Locals(units[0])[n]
				if !ok || n == "twice" != y.Func {
					t.Errorf("%s in %s is %+v", n, file, y)
				}
				if n == "hidden" {
					hidden[y.Addr] = true
				}
			}
		}
		if len(hidden) != 2 {
			t.Errorf("the places of both variables called hidden: %v", hidden)
		}
		facts, err := Look(im.Path)
		if err != nil || facts.Foreign != "" && facts.Foreign != "arm64" || facts.Bare || facts.Stripped {
			t.Errorf("%+v, %v", facts, err)
		}
		parts, err := im.Parts()
		if err != nil || parts.Prot(main.Addr, 4096) != Read|Exec || parts.Prot(im.Globals["?points@@3HA"].Addr, 4096) != Read|Write {
			t.Errorf("%+v, %v", parts, err)
		}
	})
}

// The program says of each of its files what its objects look like.
func TestWindowsDetails(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		im, err := Open(wincc.Link(t, compile("main.cpp", windowsMain), compile("other.cpp", windowsOther)))
		if err != nil {
			t.Fatal(err)
		}
		d, err := im.Details()
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		names, threads := im.Variables()
		for _, c := range []struct{ file, source, old, new, want string }{
			{"main.cpp", windowsMain, "", "", ""},
			{"main.cpp", windowsMain, "int x;", "int y, x;", "Hero"},
			{"main.cpp", windowsMain, "int points = 3", "float points = 3", "variable points"},
			{"main.cpp", windowsMain, "static int hidden = 4", "static double hidden = 4", "variable hidden"},
			{"other.cpp", windowsOther, "", "", ""},
			{"other.cpp", windowsOther, "double b;", "float b;", "Dot"},
		} {
			i := slices.IndexFunc(im.units, func(u unit) bool { return filepath.Base(u.path) == c.file })
			unit, addresses, err := d.Of(i)
			if err != nil {
				t.Fatal(err)
			}
			old, err := layout.ReadUnit(unit, names, addresses, threads)
			if err != nil {
				t.Fatal(err)
			}
			new, _, err := layout.Read(compile(c.file, strings.Replace(c.source, c.old, c.new, 1)), os.ReadFile)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(layout.Changed(old, new), " "); got != c.want {
				t.Errorf("%s, %s -> %s: %q changed, want %q", c.file, c.old, c.new, got, c.want)
			}
		}
	})
}

func TestWindowsOtherPDB(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		objects := []string{compile("main.cpp", windowsMain), compile("other.cpp", windowsOther)}
		first, second := wincc.Link(t, objects...), wincc.Link(t, compile("main.cpp", "extern \"C\" int main() { return 1; }\n"))
		pdb := strings.TrimSuffix(first, ".exe") + ".pdb"
		b, err := os.ReadFile(strings.TrimSuffix(second, ".exe") + ".pdb")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pdb, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(first); err == nil || !strings.Contains(err.Error(), "another build") {
			t.Errorf("with the PDB of another program: %v", err)
		}
		if err := os.Remove(pdb); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(first); err == nil {
			t.Error("no error without a PDB")
		}
	})
}

func TestWindowsDamaged(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile wincc.Compile) {
		app := wincc.Link(t, compile("main.cpp", windowsMain), compile("other.cpp", windowsOther))
		random := rand.New(rand.NewPCG(3, 4))
		for _, path := range []string{app, strings.TrimSuffix(app, ".exe") + ".pdb"} {
			good, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for range 300 {
				b := slices.Clone(good)
				if random.IntN(3) == 0 {
					b = b[:random.IntN(len(b))]
				}
				for range 20 {
					if len(b) > 0 {
						b[random.IntN(len(b))] = byte(random.Uint32())
					}
				}
				if err := os.WriteFile(path, b, 0o644); err != nil {
					t.Fatal(err)
				}
				if im, err := Open(app); err == nil {
					if d, err := im.Details(); err == nil {
						for i := range im.units {
							d.Of(i)
						}
						d.Close()
					}
				}
			}
			if err := os.WriteFile(path, good, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	})
}
