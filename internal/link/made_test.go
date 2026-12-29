package link

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestCounterparts(t *testing.T) {
	read := func(list string) (out []obj.Made) {
		for _, s := range strings.Split(list, ";") {
			if s != "" {
				s, past, _ := strings.Cut(s, "<")
				around, text, _ := strings.Cut(s, ":")
				m := obj.Made{Around: around, Text: text}
				if past != "" {
					m = obj.Made{Text: past}.Edited(m)
				}
				out = append(out, m)
			}
		}
		return out
	}
	for _, c := range []struct {
		name, was, is string
		pairs         []int
		clear         bool
	}{
		{"nothing", ":a;:b", ":a;:b", []int{0, 1}, true},
		{"swapped", ":a;:b", ":b;:a", []int{1, 0}, true},
		{"one more", ":a;:b", ":c;:a;:b", []int{-1, 0, 1}, true},
		{"one gone", ":a;:b", ":b", []int{1}, true},
		{"one edited", ":a x;:b", ":a y;:b", []int{0, 1}, true},
		{"one edited, the other moved", ":a x;:b", ":b;:a y", []int{1, -1}, false},
		{"both edited", ":a x;:b x", ":a y;:b y", []int{0, 1}, true},
		{"both edited, nothing in common", ":a;:b", ":c;:d", []int{-1, -1}, false},
		{"both edited and swapped", ":a x;:b x", ":b y;:a y", []int{-1, -1}, false},
		{"one edited, one more", ":a x;:b x", ":c x;:a y;:b x", []int{-1, 0, 1}, true},
		{"one of the same more", ":a;:b", ":a;:a;:b", []int{-1, -1, 1}, false},
		{"another number, and one gone", ":f s 13;:f t 10", ":f t 12", []int{1}, true},
		{"both texts edited, but not the numbers", ":f s 13;:f t 10", ":f u 13;:f v 10", []int{0, 1}, true},
		{"one gone, another with its number elsewhere", ":f s 13;:f t 10", ":f t 10;:f v 13", []int{1, -1}, true},
		{"one more in front in a function of one line", ":void on { b f s }", ":f e;:f s", []int{-1, 0}, true},
		{"one more, and only a common word stayed", ":f w s", ":f w t;:f i u", []int{-1, -1}, false},
		{"one of the same more, elsewhere", ":a;:b", ":b;:a;:a", []int{1, -1, -1}, false},
		{"the same", ":a;:a", ":a;:a", []int{0, 1}, true},
		{"the same in other blocks", "x:a;y:a", "y:a;x:a", []int{1, 0}, true},
		{"another condition", "x:a;y:a", "z:a;y:a", []int{0, 1}, true},
		{"one gone, another somewhere else", ":a;:b", ":b;:c", []int{1, -1}, true},
		{"one gone, others above share a common word", ":i a;:i b", ":i c;:w d;:i a", []int{-1, -1, 0}, true},
		{"one gone or edited and moved", ":i a;:w b", ":w c;:i a", []int{-1, 0}, false},
		{"one gone, two in its place", ":a;:i b", ":a;:i c;:w d", []int{0, -1, -1}, false},
		{"one edited, one more there", ":a;:b c d e", ":a;:f g;:b c d h", []int{0, -1, 1}, true},
		{"the others swapped", ":a;:b;:c", ":c;:d;:a", []int{2, -1, 0}, false},
		{"back again", ":b|:a", ":a;:b", []int{1, 0}, true},
		{"back again, and one gone", ":b;:c|:a", ":a;:b", []int{2, 0}, true},
		{"back again instead of another", ":a;:c|:b", ":a;:b", []int{0, 2}, true},
		{"like one that was there, but moved", "x:a|y:a", "y:a", []int{0}, true},
		{"one back of two", ":b|:a;:a", ":a;:b", []int{-1, 0}, true},
		{"all edited, and undone with one gone", ":a<k;:b<l;:c", ":k;:l", []int{0, 1}, true},
		{"edited, gone and back as it was first", ":b|:a<k", ":k;:b", []int{1, 0}, true},
		{"what it was once is another now", ":b<a;:c", ":a;:b d;:c", []int{-1, 0, 1}, true},
		{"all gone", ":a;:b", "", nil, true},
	} {
		was, gone, _ := strings.Cut(c.was, "|")
		pairs, clear := counterparts(read(was), read(gone), read(c.is))
		if clear != c.clear || clear && !slices.Equal(pairs, c.pairs) {
			t.Errorf("%s: %v %v, want %v %v", c.name, pairs, clear, c.pairs, c.clear)
		}
	}
}

// The names follow the statements, also over several saves.
func TestNamesMadeByMacros(t *testing.T) {
	t.Parallel()
	const macros = "#define CAT_(a, b) a##b\n#define CAT(a, b) CAT_(a, b)\n#define COUNT(x) { static long CAT(hits_, __LINE__); use(CAT(hits_, __LINE__) += x); }\n"
	const own = "static int fixed1, fixed2;\n"
	for _, how := range []string{"gcc a.c", "gcc -O2 a.c", "g++ a.cpp", "clang a.c", "clang -O2 a.c", "clang++ a.cpp", "clang -target arm64-apple-macos11 a.c", "clang++ -O2 -target arm64-apple-macos11 a.cpp"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			args := strings.Fields(how)
			file := args[len(args)-1]
			dir := t.TempDir()
			read := func(body string) *obj.File {
				t.Helper()
				in, out := filepath.Join(dir, file), filepath.Join(dir, "a.o")
				if err := os.WriteFile(in, []byte(macros+own+"void use(long);\nvoid show(void) {\n"+body+"use(fixed1++ + fixed2++);\n}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if b, err := exec.Command(args[0], append(slices.Clone(args[1:len(args)-1]), "-g", "-c", in, "-o", out)...).CombinedOutput(); err != nil {
					t.Skipf("%v: %s", err, b)
				}
				open := obj.Open
				if slices.Contains(args, "-O2") {
					open = obj.OpenOptimised
				}
				f, err := open(out)
				if err != nil {
					t.Fatal(err)
				}
				if _, f.Lambdas, f.Made, err = layout.ReadAll(out, os.ReadFile); err != nil {
					t.Fatal(err)
				}
				f.Made = slices.DeleteFunc(f.Made, func(m obj.Made) bool { return m.Counts })
				return f
			}
			names := func(f *obj.File) string {
				var out []string
				for _, m := range f.Made {
					if !m.Gone {
						if out = append(out, m.Name); !f.Keeps(m) {
							t.Errorf("no memory has the name %s", m.Name)
						}
					}
				}
				return strings.Join(out, " ")
			}
			p := &Program{Objects: map[string]*obj.File{"a": read("COUNT(1)\nCOUNT(2)\n")}}
			for _, c := range [][2]string{
				{"COUNT(1)\nCOUNT(2)\n", "hits_7 hits_8"},
				{"\nCOUNT(1)\nCOUNT(2)\n", "hits_7 hits_8"},
				{"\nCOUNT(2)\nCOUNT(1)\n", "hits_8 hits_7"},
				{"\nCOUNT(3)\nCOUNT(2)\nCOUNT(1)\n", "hits_8_2 hits_8 hits_7"},
				{"COUNT(2)\n", "hits_8"},
				{"COUNT(4)\nCOUNT(2)\n", "hits_7_2 hits_8"},
				{"COUNT(1)\nCOUNT(2)\nCOUNT(3)\n", "hits_7 hits_8 hits_8_2"},
			} {
				f, err := p.Call("a", read(c[0]), nil)
				if err != nil {
					t.Fatalf("%q: %v", c[0], err)
				}
				if got := names(f); got != c[1] {
					t.Errorf("%q: %s, want %s", c[0], got, c[1])
				}
				p.Objects["a"] = f
			}
			if _, err := p.Call("a", read("COUNT(5)\nCOUNT(6)\n"), nil); err == nil {
				t.Error("three others became two")
			}
		})
	}
}
