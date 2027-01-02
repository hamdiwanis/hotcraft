package layout

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/wincc"
)

const forWindows = `
struct Base { int b; virtual ~Base() {} virtual int go() { return b; } };
struct Hero : Base { int x; char name[8]; unsigned low : 3, high : 4; int go() { return x; } };
namespace a { struct Dot { int x; }; union Any { int i; float f; }; enum class Mode : unsigned char { OFF, ON }; }
namespace { struct Hidden { short s; }; }
template <class T> struct Box { T it; static int count; };
template <class T> int Box<T>::count = 1;
typedef struct { int q; } Plain;
struct Link { Link *next; struct Later *later; int (*call)(int); struct { int in; } deep; union { int one; float other; }; };
Hero hero;
a::Dot dots[3];
a::Any any;
a::Mode mode;
Hidden hidden;
Box<Hero> box;
Plain plain;
Link link;
thread_local long long mine;
static int all[4];
int a_function(int n) { return n; }
int uses() { return hidden.s + all[1] + Box<Hero>::count + (int)mine; }
int blocks(int k) {
	if (k) { static int n = 1; n++; return n; }
	static int m = 1;
	m++;
	{ static int n = 2; n--; return n; }
}
`

func TestWindows(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		read := func(source string) Types {
			types, _, err := Read(compile("a.cpp", source), os.ReadFile)
			if err != nil {
				t.Fatal(err)
			}
			return types
		}
		first := read(forWindows)
		for n, want := range map[string]string{"?hero@@3UHero@@A": "Hero", "?plain@@3UPlain@@A": "Plain", "?box@@3U?$Box@UHero@@@@A": "Box<Hero>"} {
			if got := first["object "+n]; got != want {
				t.Errorf("%s is an object of %q, want %q", n, got, want)
			}
		}
		for _, c := range []struct{ old, new, want string }{
			{"", "", ""},
			{"int x; char name", "int y, x; char name", "Box<Hero> Hero"},
			{"char name[8]", "char name[9]", "Hero"},
			{"int b; virtual", "int b, c, d; virtual", "Base Box<Hero> Hero"},
			{"low : 3, high : 4", "low : 4, high : 3", "Hero"},
			{"int i; float f;", "int i; double f;", "a::Any"},
			{"Dot { int x; }", "Dot { float x; }", "a::Dot"},
			{"OFF, ON", "ON, OFF", "enum a::Mode"},
			{"OFF, ON", "OFF, ON, WARM", ""},
			{"short s", "int s", "(anonymous namespace)::Hidden"},
			{"int q", "int q, r", "Plain"},
			{"Link *next; struct Later *later", "struct Later *later; Link *next", "Link"},
			{"(*call)(int)", "(*call)(int, int)", "Link"},
			{"int in;", "int in, out;", "Link"},
			{"int one; float other;", "int one; double other;", "Link"},
			{"long long mine", "double mine", "variable mine"},
			{"all[4]", "all[5]", "variable all"},
			{"T it;", "T it; int more;", "Box<Hero>"},
			{"static int n = 1; n++; return n;", "static int n = 1; n += 2; return n;", ""},
			{"{ static int n = 1; n++; return n; }\n\tstatic int m = 1;\n\tm++;\n\t{ static int n = 2; n--; return n; }", "{ static int n = 2; n--; return n; }\n\tstatic int m = 1;\n\tm++;\n\t{ static int n = 1; n++; return n; }", "blocks of blocks::n"},
			{"int uses", "struct New { int n; } fresh;\nint uses", ""},
		} {
			got := Changed(first, read(strings.Replace(forWindows, c.old, c.new, 1)))
			slices.Sort(got)
			got = slices.DeleteFunc(got, func(s string) bool { return strings.HasPrefix(s, "kind of ") })
			if s := strings.Join(got, " "); s != c.want && !(c.want == "Hero" && s == "Box<Hero> Hero") {
				t.Errorf("%s -> %s: %q changed, want %q", c.old, c.new, s, c.want)
			}
		}
	})
}

func TestWindowsPlaces(t *testing.T) {
	wincc.Each(t, func(t *testing.T, compile func(name, source string, options ...string) string) {
		places, _, err := Places(compile("a.cpp", "int one(int i) {\n\treturn i;\n}\n\nstruct S {\n\tint two() {\n\t\treturn 2;\n\t}\n};\nint three() { return S().two(); }\n"))
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range map[string]int{"?one@@YAHH@Z": 1, "?two@S@@QEAAHXZ": 6, "?three@@YAHXZ": 10} {
			if p := places[n]; p.Line != line || filepath.Base(p.File) != "a.cpp" {
				t.Errorf("%s is at %+v, want line %d", n, p, line)
			}
		}
	})
}
