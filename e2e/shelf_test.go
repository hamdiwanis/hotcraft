package e2e

import (
	"slices"
	"strings"
	"syscall"
	"testing"
)

// hcc only compiles what changed since it last started with the program, and saves go
// live as ever.
func TestSecondStart(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	a := build(t, "app")
	a.env = []string{"HOME=" + home, "XDG_CACHE_HOME=" + home, "HOTCRAFT_CACHE="}
	begin := func(want ...string) {
		t.Helper()
		a.start("off", nil)
		a.poll("hcc to know every file", func() bool {
			return slices.ContainsFunc(a.snapshot(&a.fast), func(l string) bool { return strings.Contains(l, "compiled every file once") })
		})
		var got []string
		for _, c := range a.snapshot(&a.cc) {
			for _, f := range []string{"hot.cpp", "main.cpp", "other.cpp", "util.c"} {
				if strings.Contains(c, " "+f+" ") || strings.Contains(c, "/"+f+" ") || strings.HasSuffix(c, f) {
					got = append(got, f)
				}
			}
		}
		slices.Sort(got)
		// What hcc's own options change is compiled once more without them.
		if got = slices.Compact(got); !slices.Equal(got, want) {
			t.Errorf("it compiled %q at the start, want %q:\n%s", got, want, strings.Join(a.snapshot(&a.cc), "\n"))
		}
	}
	again := func() {
		t.Helper()
		a.cmd.Process.Signal(syscall.SIGTERM)
		<-a.done
		a.sh("sh", "build.sh")
		a = &app{t: t, dir: a.dir, env: a.env, done: make(chan error, 1)}
	}
	begin("hot.cpp", "main.cpp", "other.cpp", "util.c")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	again()
	begin("main.cpp")
	again()
	begin()
	a.patched(a.edit("main.cpp", `"v2"`, `"v3"`), "label()")
	a.want(a.next(), "label", "v3")
	a.patched(a.edit("other.cpp", "scale(7)", "scale(8)"), "other_scaled()")
	a.patched(a.edit("app.h", "x * 1", "x * 2"), "*")
}
