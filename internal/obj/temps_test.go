package obj

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

const temporaries = `
struct dev { const char *name; long &&total; };
extern int f();
namespace ns {
	static const dev devs[2] = { { "a", 0L }, { "b", 0L } };
	const dev made[2] = { { "a", 0L }, { "b", f() } };
	struct in { const char *name; long &&deep; };
	struct out { in &&inner; };
	static const out outs[2] = { { { "a", 1L } }, { { "b", 2L } } };
}
static const dev (&&left)[2] = { { "a", 0L }, { "b", 0L } };
long &&lone = 5L;
long use(int i) {
	static const dev in[2] = { { "a", 0L }, { "b", 0L } };
	return ns::devs[i].total++ + ns::made[i].total++ + ns::outs[i].inner.deep++ + left[i].total++ + in[i].total++ + lone++;
}
`

func checkTemporaries(t *testing.T, compile func(t *testing.T, ext, text string, flags ...string) *File, under string) {
	const devs, outs, in = "_ZN2nsL4devsE", "_ZN2nsL4outsE", "_ZZ3useiE2in"
	want := map[string]string{
		"_ZGRN2nsL4devsE_": devs + "[0].total", "_ZGRN2nsL4devsE0_": devs + "[1].total",
		"_ZGRN2nsL4outsE_": outs + "[0].inner", "_ZGRN2nsL4outsE0_": "(*" + outs + "[0].inner)[0].deep",
		"_ZGRN2nsL4outsE1_": outs + "[1].inner", "_ZGRN2nsL4outsE2_": "(*" + outs + "[1].inner)[0].deep",
		"_ZGRZ3useiE2in_": in + "[0].total", "_ZGRZ3useiE2in0_": in + "[1].total",
		"_ZGR4lone_": "lone",
	}
	f := compile(t, ".cpp", temporaries, "-std=c++17", "-O2")
	opt, err := OpenOptimised(f.Path)
	if err != nil {
		t.Fatal(err)
	}
	for n, path := range opt.Temps {
		if n = strings.TrimPrefix(n, under); want[n] != path {
			t.Errorf("optimised: %s is %s, want %q", n, path, want[n])
		}
	}

	f = compile(t, ".cpp", temporaries, "-std=c++17", "-O0")
	if f, err = Open(f.Path); err != nil {
		t.Fatal(err)
	}
	for n, path := range want {
		if got := f.Temps[under+n]; got != path {
			t.Errorf("%s is %q, want %s", n, got, path)
		}
	}
	for _, path := range []string{devs, outs, in} {
		if r := f.Rows[path]; r == nil || !r.Fixed || len(r.Rows) != 2 || !slices.ContainsFunc(r.Rows[1], func(c Cell) bool { return c.Memory }) {
			t.Errorf("the rows of %s are %+v", path, r)
		}
	}
	loose, count := f.Loose(nil)
	if left := under + "_ZL4left"; count[left] != 2 || (f.Defs[left] == nil) != (len(loose) == 2) {
		t.Errorf("%d are only known by a number, of %v", len(loose), count)
	}
	for n := range f.Temps {
		if strings.Contains(n, "made") {
			t.Errorf("%s is in a table that the program fills", n)
		}
	}
}

func TestTemporaries(t *testing.T) {
	under := ""
	if runtime.GOOS == "darwin" {
		under = "_"
	}
	checkTemporaries(t, compile, under)
}

func TestMachOTemporaries(t *testing.T) { checkTemporaries(t, forMac, "_") }
