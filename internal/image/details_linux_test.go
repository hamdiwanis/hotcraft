package image

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
)

func TestDetails(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"both.h":  "inline int twice(int x) { return 2 * x; }\n",
		"x.cpp":   "#include \"both.h\"\nstruct InX { int a; } x;\nthread_local int each;\nint inX(int n) { return twice(n) + x.a + each; }\nint main() { return inX(0); }\n",
		"y.cpp":   "#include \"both.h\"\nstruct InY { int b; } y;\nstatic int own;\nint inY(int n) { return twice(n) + y.b + own; }\n",
		"data.c":  "struct Data { int c; } NAME;\n",
		"again.c": "struct Again { int d; };\nint NAME(struct Again *a) { return a->d; }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	made := func(out string, options ...string) string {
		build(t, dir, "", append(options, "-c", "-o", out)...)
		return out
	}
	objects := func(options ...string) []string {
		with := func(more ...string) []string { return append(slices.Clone(options), more...) }
		return []string{made("x.o", with("x.cpp")...), made("y.o", with("y.cpp")...), made("data.o", with("data.c", "-DNAME=once")...),
			made("one.o", with("again.c", "-DNAME=one")...), made("two.o", with("again.c", "-DNAME=two")...)}
	}
	for name, options := range map[string]string{"plain": "-g", "old": "-g -gdwarf-4", "compressed": "-g -gz", "fixed": "-g -fno-pie -no-pie"} {
		t.Run(name, func(t *testing.T) {
			o := strings.Fields(options)
			build(t, dir, "", slices.Concat(o, []string{"-o", "app"}, objects(o...))...)
			im, err := Open(filepath.Join(dir, "app"))
			if err != nil {
				t.Fatal(err)
			}
			d, err := im.Details()
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			structs := map[string]string{"x.cpp": "InX", "y.cpp": "InY", "data.c": "Data", "again.c": "Again"}
			variables := map[string]string{"x.cpp": "x", "y.cpp": "y", "data.c": "once"}
			owners, units := im.Owners(), map[string]int{}
			names, threads := im.Variables()
			for i, u := range im.units {
				base := filepath.Base(u.path)
				if structs[base] == "" {
					continue // of the C library
				}
				unit, addresses, err := d.Of(i)
				if err != nil || unit == nil {
					t.Fatalf("%s: %v, %v", u.path, unit, err)
				}
				types, err := layout.ReadUnit(unit, names, addresses, threads)
				if err != nil {
					t.Fatal(err)
				}
				units[base] = i
				for f, n := range structs {
					if (types[n] != "") != (f == base) {
						t.Errorf("%s has %s: %q", base, n, types[n])
					}
				}
				if v := variables[base]; v != "" && types["object "+v] != structs[base] {
					t.Errorf("%s in %s isn't %s: %q", v, base, structs[base], types)
				}
			}
			if len(units) != len(structs) {
				t.Errorf("found %v", units)
			}
			for n, of := range map[string]string{"_Z3inXi": "x.cpp", "_Z3inYi": "y.cpp"} {
				if i, ok := owners[im.Globals[n].Addr]; !ok || i != units[of] {
					t.Errorf("%s isn't from %s", n, of)
				}
			}
			if i, ok := owners[im.Globals["_Z5twicei"].Addr]; ok && i == units["y.cpp"] {
				t.Error("the copy of twice() is from the other file")
			}
			at := im.Globals["x"]
			if got, fixed := im.Holds(at.Addr) && im.Holds(at.Addr+at.Size-1), name == "fixed"; got != fixed || im.Holds(1) {
				t.Errorf("the address of x is fixed: %v", got)
			}
			if names[at.Addr] != "x" || !slices.Equal(threads, []string{"each"}) || im.Quiet() {
				t.Errorf("x is %q, thread-local are %q", names[at.Addr], threads)
			}
		})
	}
	t.Run("twice", func(t *testing.T) {
		build(t, dir, "", append([]string{"-o", "app", made("more.o", "-g", "data.c", "-DNAME=more")}, objects("-g")...)...)
		im, err := Open(filepath.Join(dir, "app"))
		if err != nil {
			t.Fatal(err)
		}
		d, err := im.Details()
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		for i, u := range im.units {
			if unit, _, err := d.Of(i); filepath.Base(u.path) == "data.c" && (unit != nil || err != nil) {
				t.Errorf("%s: %v, %v", u.path, unit, err)
			}
		}
	})
	t.Run("without", func(t *testing.T) {
		build(t, dir, "", append([]string{"-o", "app"}, objects()...)...)
		im, err := Open(filepath.Join(dir, "app"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := im.Details(); err == nil || !im.Quiet() {
			t.Error("it has debug information")
		}
	})
}
