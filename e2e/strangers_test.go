package e2e

import (
	"runtime"
	"strings"
	"testing"
)

// TestStrangers has a caller that hcc knows no source of. It can't get the
// new way to call a function.
func TestStrangers(t *testing.T) {
	t.Parallel()
	for _, library := range []bool{false, true} {
		t.Run(map[bool]string{false: "object", true: "library"}[library], func(t *testing.T) {
			t.Parallel()
			a := build(t, "strangers")
			db := strings.Split(a.text("compile_commands.json"), "},{")
			if !strings.Contains(db[0], "engine.c") {
				t.Fatalf("the first command isn't that of engine.c: %s", db)
			}
			a.write("compile_commands.json", "[{"+strings.Join(db[1:], "},{"))
			step, hook := "engine, which hcc has no source of, uses it", "something that hcc has no source of uses it"
			if library {
				step = "engine.so may call it"
				hook = step
				cc := []string{env("CC", "cc"), "-g", "-shared", "-fPIC", "engine.c", "-o", "engine.so"}
				if runtime.GOOS == "darwin" {
					cc = append(cc, "-undefined", "dynamic_lookup", "-install_name", "@rpath/engine.so")
				}
				a.sh(cc...)
				a.sh(env("CXX", "c++"), "-g", "-o", "app", "main.c.o", "game.c.o", "engine.so", "-Wl,-rpath,"+a.dir)
			}
			a.start("", nil)
			pid := a.next()["pid"]
			a.want(a.next(), "step", "20", "hook", "6")
			for _, c := range []struct{ old, new, why string }{
				{"int step(int n) {", "int step(int n, int more) {", "the parameters or the result of step changed, and " + step},
				{"int step(int n) {", "long step(int n) {", "the parameters or the result of step changed, and " + step},
				{"int hook(int n) {", "int hook(short n) {", "the parameters or the result of hook changed, and " + hook},
			} {
				if said := a.edit("game.c", c.old, c.new); !strings.Contains(said, "not patched") || !strings.Contains(said, c.why) {
					t.Errorf("want %q, got %q", c.why, said)
				}
				a.edit("game.c", c.new, c.old)
			}
			a.patched(a.edit("game.c", "step(int n) { return inner(n) * 10; }", "step(unsigned n) { return inner(n) * 20; }"), "step")
			a.want(a.next(), "step", "40", "hook", "6", "pid", pid)
			a.patched(a.edit("game.c", "int outer(int n)", "int outer(long n)"), "outer")
			a.patched(a.edit("game.c", "inner(int n) { return n + 1; }", "inner(int n, int by) { return n + by; }", "inner(n) *", "inner(n, 3) *", "inner(n);", "inner(n, 1);"), "inner", "outer", "step")
			a.want(a.next(), "step", "80", "hook", "6", "pid", pid)
		})
	}
}

// TestStrangersPlugin changes the results of functions that other parts of the
// program call: by their name, or with a source.
func TestStrangersPlugin(t *testing.T) {
	t.Parallel()
	a := startLibs(t)
	before := a.next()
	a.loads(true)
	if said := a.edit("plugin.cpp", `extern "C" int plugin_tls() {`, `extern "C" long plugin_tls() {`); !strings.Contains(said, "not patched") || !strings.Contains(said, "the parameters or the result of plugin_tls changed, and other code may have found it by its name (dlsym, dlopen)") {
		t.Errorf("a function that dlsym found: %s", said)
	}
	a.edit("plugin.cpp", `extern "C" long plugin_tls() {`, `extern "C" int plugin_tls() {`)
	a.edit("engine.cpp", "int engine_tls_seen() {", "long engine_tls_seen() {")
	if said := a.edit("shared.h", "int engine_tls_seen();", "long engine_tls_seen();"); !strings.Contains(said, "not patched") || !strings.Contains(said, "engine_tls_seen") {
		t.Errorf("a function that the program calls in a library: %s", said)
	}
	a.edit("engine.cpp", "long engine_tls_seen() {", "int engine_tls_seen() {")
	a.edit("shared.h", "long engine_tls_seen();", "int engine_tls_seen();")
	a.patched(a.edit("plugin.cpp", `extern "C" int plugin_part() { return part.size; }`, "static int sized(int n) { return part.size * n; }\n"+`extern "C" int plugin_part() { return sized(2); }`), "plugin_part")
	a.patched(a.edit("plugin.cpp", "static int sized(int n) { return part.size * n; }", "static long sized(int n) { return part.size * n + 5; }"), "sized(int)", "plugin_part")
	a.want(a.next(), "part", "13", "pid", before["pid"])
}
