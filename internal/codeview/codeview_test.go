package codeview

import (
	"debug/dwarf"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/coff"
	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

const program = `
namespace a { struct Dot { int x; virtual int get(int i, double d) { return x + i; } }; }
template <class T> struct Box { T it; static int count; };
template <class T> int Box<T>::count = 1;
enum Color { RED, BLUE = 7, BACK = -2 };
a::Dot dot;
Box<a::Dot> box[3];
thread_local const unsigned char *bytes;
Color color;
int f(int n) {
	static short kept;
	struct Own { long long wide; } own = {n};
	return kept++ + (int)own.wide + Box<a::Dot>::count + dot.get(1, 2);
}
`

func read(t *testing.T, path string) *coff.Object {
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	o, err := coff.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestObject(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		i, err := Object(read(t, compile("a.cpp", program)))
		if err != nil {
			t.Fatal(err)
		}
		types := map[string]string{}
		tags := map[string]dwarf.Tag{}
		r := i.Reader()
		for {
			e, err := r.Next()
			if err != nil {
				t.Fatal(err)
			}
			if e == nil {
				break
			}
			n, _ := e.Val(dwarf.AttrName).(string)
			if n == "" || tags[n] != 0 {
				continue
			}
			tags[n] = e.Tag
			if at, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok {
				of, err := i.Type(at)
				if err != nil {
					t.Fatal(err)
				}
				types[n] = of.String()
			}
		}
		for n, want := range map[string]string{"dot": "struct Dot", "box": "[3]struct Box<a::Dot>", "bytes": "*const unsigned char", "color": "enum Color {RED=0; BLUE=7; BACK=-2}", "kept": "short", "f": "int", "wide": "long long", "count": "int", "it": "struct Dot"} {
			if types[n] != want {
				t.Errorf("%s is a %q, want %q", n, types[n], want)
			}
		}
		for n, want := range map[string]dwarf.Tag{"a": dwarf.TagNamespace, "Dot": dwarf.TagStructType, "Own": dwarf.TagStructType, "BACK": dwarf.TagEnumerator, "f": dwarf.TagSubprogram} {
			if tags[n] != want {
				t.Errorf("%s is a %v, want %v", n, tags[n], want)
			}
		}
	})
}

func TestTypesElsewhere(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		o := read(t, compile("a.cpp", program))
		for _, p := range o.Sections {
			if p.Name == ".debug$T" { // as with /Zi
				p.Data = append([]byte{4, 0, 0, 0, 34, 0, 0x15, 0x15}, make([]byte, 32)...)
			}
		}
		if _, err := Object(o); err == nil {
			t.Error("no error for types that are in a PDB")
		}
	})
}

// A file that was cut off or overwritten gives an error or wrong names, but no panic.
func TestDamaged(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		path := compile("a.cpp", program)
		good := read(t, path)
		random := rand.New(rand.NewPCG(1, 2))
		for range 3000 {
			o := *good
			o.Sections = slices.Clone(good.Sections)
			for i, p := range o.Sections {
				if len(p.Data) == 0 || len(p.Name) < 6 || p.Name[:6] != ".debug" {
					continue
				}
				q := *p
				if q.Data = slices.Clone(p.Data); random.IntN(4) == 0 {
					q.Data = q.Data[:random.IntN(len(q.Data))]
				}
				for range random.IntN(4) {
					if len(q.Data) > 0 {
						q.Data[random.IntN(len(q.Data))] = byte(random.Uint32())
					}
				}
				o.Sections[i] = &q
			}
			Object(&o)
		}
	})
}
