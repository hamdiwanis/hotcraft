package layout

import (
	"slices"
	"strings"
	"testing"
)

// Memory that only a void* leads to gets its type from the name in the code.
func TestAliases(t *testing.T) {
	const program = `
struct P1 { int a, b; }; struct P2 { int b, a; }; struct Twin { int a, b; }; struct Fast {}; struct Safe {};
struct Base { virtual int f(); }; struct Cat : Base { virtual int g(); }; struct Dog : Base { virtual int h(); };
template <int N> struct Buf { int d[N]; int n; };
enum { size = 4 };
using B = P1;
typedef P1 *Pointer;
typedef const P1 Pair[2];
using Again = B;
using Sized = Buf<size>;
using Policy = Fast;
using Animal = Cat;
typedef int Number;
struct Holder { using Inner = P1; Inner *at; };
void *p;
int one() { return ((B *)p)->a; }
int two() { return ((Pointer)p)->a; }
int three() { return (*(Pair *)p)[1].a; }
int four() { return ((Again *)p)->a; }
int five() { return ((Sized *)p)->n; }
int six() { using Local = P1; return static_cast<Local *>(p)->a; }
int seven() { Policy one = *(Policy *)p; return sizeof(one); }
int eight() { return ((Animal *)p)->f(); }
int nine() { return *(Number *)p; }
int ten(Holder *h) { return h->at->a; }
`
	for _, c := range []struct{ old, new, want string }{
		{"using B = P1", "using B = P2", "alias Again, alias B"},
		{"typedef P1 *Pointer", "typedef P2 *Pointer", "alias Pointer"},
		{"typedef P1 *Pointer", "typedef Twin *Pointer", ""},
		{"typedef const P1 Pair", "typedef const P2 Pair", "alias Pair"},
		{"typedef const P1 Pair[2]", "typedef P1 Pair[2]", ""},
		{"typedef const P1 Pair[2]", "typedef const P1 Pair[3]", "alias Pair"},
		{"size = 4", "size = 2", "alias Sized"},
		{"using Local = P1", "using Local = P2", "alias six::Local"},
		{"using Local = P1", "using Local = Twin", ""},
		{"Policy = Fast", "Policy = Safe", ""},
		{"Animal = Cat", "Animal = Dog", "alias Animal"},
		{"typedef int Number", "typedef unsigned Number", ""},
		{"struct P1 { int a, b; }", "struct P1 { int a, b, c; }", "P1"},
	} {
		got := Changed(read(t, "a.cpp", program), read(t, "a.cpp", strings.Replace(program, c.old, c.new, 1)))
		if strings.Join(got, ", ") != c.want {
			t.Errorf("%s: got %q, want %q", c.new, got, c.want)
		}
	}
	const inC = "struct P1 { int a, b; }; struct P2 { int b, a; }; typedef struct P1 B; void *p; int one(void) { return ((B *)p)->a; }"
	if got := Changed(read(t, "a.c", inC), read(t, "a.c", strings.Replace(inC, "struct P1 B", "struct P2 B", 1))); !slices.Equal(got, []string{"alias B"}) {
		t.Errorf("in C: got %q", got)
	}
}
