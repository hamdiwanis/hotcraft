package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// A project, or hcc's temporary files, can be in a folder with characters that
// mean something to a compiler, a shell or a debugger.
func TestOddFolders(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ project, temporary, mode string }{
		{"a=b", "t", "all"}, {"tool", "t=u", "all"}, // compilers get their maps of folders as old=new
		{"a b,c#d", "t u,v#w", "off"}, {"a'b\"c", "t'u\"v", "all"},
	} {
		t.Run(c.project+", "+c.temporary+", "+c.mode, func(t *testing.T) {
			if strings.Contains(c.temporary, "=") && runtime.GOOS != "darwin" && !strings.Contains(env("CXX", "c++"), "clang") {
				t.Skip("gcc takes the last = for the end of the old name")
			}
			t.Parallel()
			top := temporary(t)
			dir, tmp := filepath.Join(top, c.project), filepath.Join(top, c.temporary)
			os.Mkdir(dir, 0o755)
			os.Mkdir(tmp, 0o755)
			a := buildIn(t, dir, sources(t, "ran"), func(string) []string { return []string{"-g", "-O0"} })
			a.env = []string{"TMPDIR=" + tmp}
			a.start(c.mode, nil)

			const callback = "std::function<int(int)> callback"
			if !strings.Contains(c.temporary, "=") {
				a.mode = "" // it may still compile what was there before
			}
			a.patched(a.edit("main.cpp", callback, "auto more = [](int x) { return x + 7; };\n\t"+callback, "r = r * 10 + callback(1)", "r = r * 10 + callback(1) + more(1) * 0"), "button(Sound&)", "*")
			a.want(a.button(), "pressed", "1")
			a.patched(a.edit("main.cpp", "auto more = [](int x) { return x + 7; };\n\t"+callback, callback, " + more(1) * 0", ""), "button(Sound&)", "*")
			a.mode = c.mode
			a.patched(a.edit("rules.cpp", "height > 1.5f ? 10 : 1", "height > 1.5f ? 50 : 1"), "bonus(float)")
			a.patched(a.edit("main.cpp", "{ slept += nap(); }", "{\n\tint more = nap();\n\tslept += more;\n}"), "frame()")
			a.patched(a.edit("game.h", "return v + v;", "T w = v; return w + v;"), "int doubled<int>(int)")
			r := a.ran()
			a.button()
			if list, said := r.ends("\n"); list != a.listed("1") {
				t.Errorf("got\n%swant\n%s\n%s", list, a.listed("1"), said)
			}

			for _, name := range []string{"gdb", "lldb"} {
				if _, err := exec.LookPath(name); err != nil {
					t.Logf("%s isn't installed", name)
					continue
				}
				d, path, at := a.debug(name), strconv.Quote(a.dir+"/main.cpp"), a.line("main.cpp", "slept += more")
				if name == "gdb" && strings.ContainsAny(c.project, `'"`) {
					path = "main.cpp" // it can't read the other one
				}
				d.do(fmt.Sprintf(map[string]string{"gdb": "break -source %s -line %d", "lldb": "breakpoint set -f %s -l %d"}[name], path, at)) // as editors do
				d.want(d.do("continue"), "frame", fmt.Sprintf("main.cpp:%d", at), "slept += more")
				d.want(d.do(map[string]string{"gdb": "info source", "lldb": "frame info"}[name]), "main.cpp")
				d.deleteAll()
				d.detach()
			}
			a.next()

			said := a.crashes("slept += more;", "slept += more + *(volatile int *)8;")
			if want := fmt.Sprintf("in frame() at main.cpp:%d", a.line("main.cpp", "slept += more")); !strings.Contains(said, want) {
				t.Errorf("want %q in\n%s", want, said)
			}
			a.goesOn("more + *(volatile int *)8", "more")
		})
	}
}
