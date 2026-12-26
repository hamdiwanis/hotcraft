package e2e

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A header that comes to lie before another one of the same name, or that
// __has_include asks for, changes what the next build gives. So does one that is
// deleted.
func TestHeadersComeAndGo(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"asks.c": "#if __has_include(\"more/opt.h\")\n#include \"more/opt.h\"\n#else\n#define N 3\n#endif\nint asks(void) { return N; }\n",
		"main.c": printing("int part(void), asks(void);\n", "part=%d asks=%d", "part(), asks()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	first := a.next()
	a.want(first, "part", "1", "asks", "3")
	a.patched(a.edit("part.c", "return V;", "return V + 10;"), "part")
	path := func(name string) string { return filepath.Join(a.dir, name) }
	a.patched(a.hears(func() { a.write("v.h", "#define V 2\n") }), "part")
	a.want(a.next(), "part", "12")
	os.Mkdir(path("more"), 0o755)
	a.next()
	a.patched(a.hears(func() { a.write("more/opt.h", "#define N 4\n") }), "asks")
	a.want(a.next(), "asks", "4")
	a.patched(a.hears(func() { os.Remove(path("v.h")) }), "part") // inc/v.h is back
	a.want(a.next(), "part", "11")
	contains(t, a.hears(func() { os.Remove(path("inc/v.h")) }), "✗", "v.h")
	a.want(a.next(), "part", "11", "asks", "4")
	a.patched(a.hears(func() { a.write("inc/v.h", "#define V 5\n") }), "part")
	a.want(a.next(), "part", "15", "asks", "4", "pid", first["pid"])
}

// The first save asks for a header, before hotcraft has compiled anything.
func TestEarlyHeaderAskedFor(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"part.c": "#define N 3\nint part(void) { return N; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0"} })
	a.stalled()
	a.start("off", nil, a.dir)
	a.next()
	a.patched(a.early("part.c", "#define N 3", "#if __has_include(\"opt.h\")\n#include \"opt.h\"\n#else\n#define N 4\n#endif"), "part")
	a.want(a.next(), "part", "4")
	a.waitLogNote("compiled every file once")
	a.patched(a.hears(func() { a.write("opt.h", "#define N 5\n") }), "part")
	a.want(a.next(), "part", "5")
}

// While hcc is paused, they wait like any other save.
func TestHeadersWhilePaused(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-manual"}, a.dir)
	a.waitLog("paused: saves wait for hcc patch")
	a.want(a.next(), "part", "2")
	waits := func(files ...string) {
		t.Helper()
		a.poll("the header to wait", func() bool { return len(a.status().Changed) == len(files) })
		a.waits(files...)
	}
	os.Remove(filepath.Join(a.dir, "v.h"))
	waits("v.h")
	a.want(a.next(), "part", "2")
	a.says("patch", "patched part")
	a.want(a.next(), "part", "1")
	a.write("v.h", "#define V 3\n")
	waits("v.h")
	a.says("patch", "patched part")
	a.want(a.next(), "part", "3")
}

// Before hotcraft has compiled anything.
func TestEarlyDeletedHeader(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"v.h": "#define V 2\n", "inc/v.h": "#define V 1\n", "part.c": "#include \"v.h\"\nint part(void) { return V; }\n",
		"main.c": printing("int part(void);\n", "part=%d", "part()"),
	}, func(string) []string { return []string{"-g", "-O0", "-Iinc"} })
	a.stalled()
	a.start("off", nil, a.dir)
	a.want(a.next(), "part", "2")
	time.AfterFunc(500*time.Millisecond, a.release)
	a.patched(a.hears(func() { os.Remove(filepath.Join(a.dir, "v.h")) }), "part")
	a.want(a.next(), "part", "1")
}
