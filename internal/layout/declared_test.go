package layout

import (
	"debug/dwarf"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A compiler describes a class only in the file that has its first virtual
// function, or its constructors, unless it's told to describe all.
func TestDeclaredClasses(t *testing.T) {
	const text = `
struct Key { int a; virtual void key(); };
struct Made { int a; Made(); Made(int); };
struct Box { int n; Key key; Made made[2]; };
void f(Box *);
void g() { Box v; f(&v); }
`
	for cxx, all := range map[string]string{"g++": "-femit-class-debug-always", "clang++": "-fstandalone-debug"} {
		if _, err := exec.LookPath(cxx); err != nil {
			continue
		}
		t.Run(cxx, func(t *testing.T) {
			read := func(edit []string, options ...string) Type {
				t.Helper()
				in, out := filepath.Join(t.TempDir(), "a.cpp"), filepath.Join(t.TempDir(), "a.o")
				if err := os.WriteFile(in, []byte(strings.NewReplacer(edit...).Replace(text)), 0o600); err != nil {
					t.Fatal(err)
				}
				if b, err := exec.Command(cxx, append([]string{"-g", "-O0", "-c", in, "-o", out}, options...)...).CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, b)
				}
				f, err := elf.Open(out)
				if err != nil {
					t.Skip(err)
				}
				defer f.Close()
				d, err := f.DWARF()
				if err != nil {
					t.Fatal(err)
				}
				for r := d.Reader(); ; {
					e, err := r.Next()
					if err != nil || e == nil {
						t.Fatal("there is no v")
					}
					if e.Tag == dwarf.TagVariable && e.Val(dwarf.AttrName) == "v" {
						is, err := TypeOf(d, e)
						if err != nil {
							t.Fatal(err)
						}
						return is
					}
				}
			}
			some, whole := read(nil), read(nil, all)
			if !some.parts[1].declared || whole.parts[1].declared {
				t.Fatalf("Key is %+v and %+v", some.parts[1], whole.parts[1])
			}
			if !some.Same(whole) || !whole.Same(some) {
				t.Errorf("not the same: %+v and %+v", some, whole)
			}
			for _, edit := range [][]string{{"int n", "long n"}, {"[2]", "[3]"}, {"Key key; Made made[2]", "Made made[2]; Key key"}} {
				if some.Same(read(edit, all)) || whole.Same(read(edit)) || whole.Same(read(edit, all)) {
					t.Errorf("the same after %q", edit)
				}
			}
			for _, edit := range [][]string{{"Key { int a", "Key { unsigned a"}, {"Made { int a", "Made { float a"}} {
				if whole.Same(read(edit, all)) {
					t.Errorf("the same after %q", edit)
				}
			}
		})
	}
}
