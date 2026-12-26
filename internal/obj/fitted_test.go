package obj

import (
	"cmp"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestFitted(t *testing.T) {
	const text = `
int printf(const char *, ...);
int puts(const char *);
int before(int a) { register int b = a; return b; }
__attribute__((optimize("O2"), noinline)) int alone(int a) { return a + 1; }
#pragma GCC push_options
#pragma GCC optimize("O2")
__attribute__((noinline)) static int fast(int a) { return a + 1; }
int loop(int n) { int s = 0; for (int i = 0; i < n; i++) printf("%d", s += fast(i)); return s; }
void none(void) { puts("a"); puts("b"); }
int frame(int n) { char *b = __builtin_alloca(n); printf("%p", b); return b[n - 1]; }
#pragma GCC pop_options
int after(int a) { char b[a]; __builtin_memset(b, 1, a); none(); return b[0] + fast(a); }
`
	list := func(flags ...string) string {
		f, err := Open(compile(t, ".c", text, flags...).Path)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, a := range f.Atoms {
			if a.Fitted {
				out = append(out, a.Name())
			}
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	want := "alone fast frame loop none"
	if v, _ := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "--version").Output(); strings.Contains(string(v), "clang") {
		want = ""
	}
	if got := list("-g", "-O0"); got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := list("-g", "-O0", "-fomit-frame-pointer"); strings.Contains(got, "before") || strings.Contains(got, "after") || want != "" && !strings.Contains(got, "loop") {
		t.Errorf("without frame pointers: %q", got)
	}
}
