package obj

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The guard of a static variable has a name in the object, but a reference to
// it may only say where in the section it is.
func TestGuards(t *testing.T) {
	const source = `int *from;
int calc();
struct S { S(); ~S(); int n; };
int before = 1;
static int zero;
int one() { static int v = calc(); return v + zero++; }
int two() { static int v = *from + 3; static S s; return v + s.n; }
inline int shared() { static int v = calc(); return v; }
int none() { static int n; return ++n + shared(); }
int own() { static thread_local int v = calc(); return v; }
int all() { static thread_local int v = calc(); static int w = calc(); return v + w; }
`
	want := map[string][]string{
		"_Z3onev":    {"_ZGVZ3onevE1v"},
		"_Z3twov":    {"_ZGVZ3twovE1s", "_ZGVZ3twovE1v"},
		"_Z6sharedv": {"_ZGVZ6sharedvE1v"},
		"_Z4nonev":   nil,
		"_Z3ownv":    nil,
		"_Z3allv":    {"_ZGVZ3allvE1w"},
	}
	for _, options := range []string{"-O0", "-O0 -fPIC", "-O0 -fno-pie", "-O0 -fPIC -fno-plt", "-O0 -fdata-sections", "-O0 -fno-threadsafe-statics"} {
		if runtime.GOOS == "darwin" && strings.Contains(options, "-fno-p") {
			continue
		}
		f := compileAs(t, ".cpp", source, append(strings.Fields(options), "-ffunction-sections")...)
		for fn, want := range want {
			if strings.Contains(options, "threadsafe") {
				want = nil
			}
			guards, all := f.Guards(def(f, fn).Atom)
			var got []string
			for _, g := range guards {
				got = append(got, g.Name[strings.Index(g.Name, "_ZGV"):])
			}
			if slices.Sort(got); !all || !slices.Equal(got, want) {
				t.Errorf("%s: %s has %q, %v, want %q", options, fn, got, all, want)
			}
		}
	}
}
