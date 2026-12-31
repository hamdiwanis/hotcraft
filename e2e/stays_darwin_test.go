package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// macOS never unloads a library with a thread-local variable, so what was
// patched in it goes on after it was closed.
func TestPluginThatStays(t *testing.T) {
	t.Parallel()
	a := buildLibsWith(t, "-DSTAYS")
	a.start("off", nil, a.dir)
	a.touch("leave")
	first := a.loads(true)
	a.want(first, "plugin", "9011", "ptls", "71")
	a.patched(a.edit("plugin.cpp", "counter * 10 + 1", "counter * 10 + 2", "return own_tls;", "return own_tls + 1000;"), "plugin_tick", "plugin_tls")
	last := a.next()
	n := last.num("tick") - first.num("tick")
	a.want(last, "plugin", itoa((901+n)*10+2), "ptls", itoa(1071+n))

	a.loads(false)
	a.patched(a.edit("plugin.cpp", "counter * 10 + 2", "counter * 10 + 3"), "plugin_tick")
	again := a.loads(true)
	if again.num("plugin")%10 != 3 || again.num("plugin") <= last.num("plugin") || again.num("ptls") <= last.num("ptls") {
		t.Errorf("after the second load: %v, before %v", again, last)
	}
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "restart") {
		t.Errorf("no restart was needed: %s", log)
	}
}

// Grand Central Dispatch keeps threads that never ran. They have no stack.
func TestUnusedThread(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": `#include <mach/mach.h>
#include <stdio.h>
#include <unistd.h>

const char *const names[] = {"1", "2"};

const char *name() { return names[1]; }
int answer() { return 1; }

int main() {
  thread_act_t thread;
  if (thread_create(mach_task_self(), &thread)) return 1;
  for (int tick = 1;; tick++) {
    printf("tick=%d name=%s answer=%d\n", tick, name(), answer());
    fflush(stdout);
    usleep(5000);
  }
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.patched(a.edit("main.cpp", "return 1; }", "return 2; }"), "answer()")
	a.want(a.next(), "answer", "2")
	a.patched(a.edit("main.cpp", `"2"}`, `"3", "4"}`), "name()")
	a.want(a.next(), "name", "3")
	if log := strings.Join(a.snapshot(&a.log), "\n"); strings.Contains(log, "can't tell") {
		t.Error(log)
	}
}

const ticking = `#include <stdio.h>
#include <unistd.h>
int other(int);
int main() {
  for (int tick = 1;; tick++) {
    printf("tick=%d other=%d\n", tick, other(tick / tick));
    fflush(stdout);
    usleep(5000);
  }
}
`

// Apple's linker doesn't say that a file is in the program if nothing of it is
// left, or if it is mixed with others.
func TestFileWithoutTrace(t *testing.T) {
	t.Parallel()
	for name, options := range map[string][]string{"thin": {"-g", "-O2", "-flto=thin"}, "full": {"-g", "-O2", "-flto"}, "one command": {"-g", "-O1", "-flto"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": "int other(int x) { return x * 3; }\n"}, func(string) []string { return options })
			if name == "one command" {
				cmd := exec.Command("c++", append(options, "main.cpp", "other.cpp", "-o", "app")...)
				cmd.Dir = a.dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			if said := a.edit("other.cpp", "x * 3", "x * 5"); !strings.Contains(said, "not patched") {
				t.Errorf("not refused: %s", said)
			}
			a.want(a.next(), "other", "3")
		})
	}
	const other, empty = "int other(int x) { return x * 3; }\n", "#include <cstdio>\n"
	debug := func(string) []string { return []string{"-g", "-O0"} }
	setup := func(a *app) string {
		return empty + "static struct Setup { Setup() { fclose(fopen(\"" + a.dir + "/made\", \"w\")); } } setup;\n"
	}
	made := func(a *app) bool { _, err := os.Stat(a.dir + "/made"); return err == nil }
	const unknown = "the program has nothing of it so far, so hcc can't tell whether it is part of it"
	build := func(a *app) []string { return []string{"-build", "sh '" + a.dir + "/build.sh'"} }
	t.Run("empty", func(t *testing.T) {
		t.Parallel()
		a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": other, "empty.cpp": empty}, debug)
		a.start(os.Getenv("HOTCRAFT_FAST"), build(a))
		first := a.next()
		contains(t, a.edit("empty.cpp", empty, setup(a)), "empty.cpp: "+unknown, "needs a build and a restart")
		a.patched(a.edit("other.cpp", "x * 3", "x * 5"), "other(int)")
		a.want(a.next(), "other", "5", "pid", first["pid"])
		a.hcc("restart")
		a.poll("the constructor", func() bool { return made(a) })
	})
	for name, build := range map[string]string{"recorded": "c++ -g -O0 -c main.cpp && c++ -g -O0 -c other.cpp && c++ -g -O0 -c empty.cpp && c++ -g main.o other.o empty.o -o app", "recorded, one command": "c++ -g -O0 main.cpp other.cpp empty.cpp -o app"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := scratch(t, map[string]string{"main.cpp": ticking, "other.cpp": other, "empty.cpp": empty})
			a.cwd, a.env = a.dir, []string{"XDG_CACHE_HOME=" + filepath.Join(t.TempDir(), "cache")}
			a.running(build)
			contains(t, a.edit("empty.cpp", empty, setup(a)), "empty.cpp: "+unknown)
			a.patched(a.edit("other.cpp", "x * 3", "x * 5"), "other(int)")
			a.want(a.next(), "other", "5")
		})
	}
	for _, once := range []bool{false, true} {
		t.Run(fmt.Sprintf("filled, once %v", once), func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": other, "empty.cpp": empty}, debug)
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			const added = empty + "int added(int x) { static int n = 40; return n + x; }\n"
			if once {
				a.write("empty.cpp", added)
			} else {
				contains(t, a.edit("empty.cpp", empty, added), unknown)
			}
			contains(t, a.edit("other.cpp", other, "int added(int);\nint other(int x) { return added(x); }\n"), "✓ patched")
			a.want(a.next(), "other", "41")
			contains(t, a.edit("empty.cpp", "n + x", "n + x + 1"), "✓ patched")
			a.want(a.next(), "other", "42")
		})
	}
	t.Run("of another program", func(t *testing.T) {
		t.Parallel()
		const user = "#include \"a.h\"\n"
		a := buildFiles(t, map[string]string{"main.cpp": ticking, "a.h": "template <class T> T thrice(T x) { return x * 3; }\n", "cc-facade.cpp": user + "static int more = 0;\nint other(int x) { return thrice(x) + more; }\n"}, debug)
		a.write("copy.cpp", user+"template int thrice(int);\n")
		a.write("merged.cpp", "int merged() { return 1; }\n")
		some := []command{a.command("copy.cpp"), a.command("merged.cpp", "-flto")}
		for _, c := range some {
			a.sh(c.Arguments...)
		}
		a.commands(func(db []command) []command { return append(db, some...) })
		a.start(os.Getenv("HOTCRAFT_FAST"), build(a))
		first := a.next()
		contains(t, a.edit("merged.cpp", "1", "2"), "merged.cpp: not part of this program")
		contains(t, a.edit("copy.cpp", user, setup(a)+user+"int wrong = nothing;\n"), unknown)
		contains(t, a.edit("a.h", "x * 3", "x * 5"), "✓ patched")
		contains(t, a.edit("cc-facade.cpp", "+ more", "+ more + 1"), "✓ patched")
		a.want(a.next(), "other", "6", "pid", first["pid"])
		if made(a) {
			t.Error("the setup of another program ran")
		}
	})
	t.Run("of the second program", func(t *testing.T) {
		t.Parallel()
		a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": other, "empty.cpp": empty}, debug)
		link := "c++ -g -o first main.cpp.o other.cpp.o"
		a.sh(strings.Fields(link)...)
		a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-build", "sh '" + a.dir + "/build.sh' && cd '" + a.dir + "' && " + link, "-and", "'" + a.dir + "/app'"}, a.dir+"/first")
		_, pid, _ := strings.Cut(a.waitLog("app: watching"), "pid ")
		a.waitLog("first: watching")
		from := len(a.snapshot(&a.log))
		a.write("empty.cpp", setup(a))
		a.waitLogFrom(from, "app: empty.cpp: "+unknown)
		a.hccArgs("restart", "-pid", strings.Fields(pid)[0])
		a.poll("the constructor", func() bool { return made(a) })
	})
	t.Run("cc.cpp", func(t *testing.T) {
		t.Parallel()
		a := scratch(t, map[string]string{"cc.cpp": ticking, "other.cpp": "static int more = 0;\nint other(int x) { return x * 3 + more; }\n"})
		a.cwd, a.env = a.dir, []string{"XDG_CACHE_HOME=" + filepath.Join(t.TempDir(), "cache")}
		a.running("c++ -g -O0 cc.cpp other.cpp -o app")
		a.patched(a.edit("other.cpp", "x * 3", "x * 5"), "other(int)")
		a.want(a.next(), "other", "5")
	})
	t.Run("with a mistake elsewhere", func(t *testing.T) {
		t.Parallel()
		a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": other, "empty.cpp": empty}, debug)
		a.start(os.Getenv("HOTCRAFT_FAST"), build(a))
		contains(t, a.edit("other.cpp", "x * 3", "x * nope"), "compile error")
		a.write("empty.cpp", setup(a))
		time.Sleep(700 * time.Millisecond)
		from := len(a.snapshot(&a.log))
		a.write("other.cpp", strings.Replace(other, "3", "5", 1))
		a.waitLogFrom(from, "empty.cpp: "+unknown)
		a.poll("the fix", func() bool { return a.next()["other"] == "5" })
		a.hcc("restart")
		a.poll("the constructor", func() bool { return made(a) })
	})
	t.Run("after a failed build", func(t *testing.T) {
		t.Parallel()
		a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": other, "empty.cpp": empty}, debug)
		a.start(os.Getenv("HOTCRAFT_FAST"), build(a))
		contains(t, a.edit("empty.cpp", empty, empty+"int wrong = nothing;\n"), unknown)
		a.hcc("restart")
		if _, err := os.Stat(a.dir + "/empty.cpp.o"); err == nil {
			t.Error("the build left the object file")
		}
		contains(t, a.edit("empty.cpp", empty+"int wrong = nothing;\n", setup(a)), "empty.cpp: "+unknown)
		a.hcc("restart")
		a.poll("the constructor", func() bool { return made(a) })
	})
	t.Run("restart without a build", func(t *testing.T) {
		t.Parallel()
		a := buildFiles(t, map[string]string{"main.cpp": ticking, "other.cpp": other}, debug)
		a.write("empty.cpp", empty)
		c := a.command("empty.cpp")
		a.sh(c.Arguments...)
		a.commands(func(db []command) []command { return append(db, c) })
		link := "c++ -g -o first main.cpp.o other.cpp.o"
		a.sh(strings.Fields(link)...)
		a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-p", a.dir, "-and", "'" + a.dir + "/app'"}, a.dir+"/first")
		_, pid, _ := strings.Cut(a.waitLog("app: watching"), "pid ")
		a.waitLog("first: watching")
		from := len(a.snapshot(&a.log))
		a.write("other.cpp", strings.Replace(other, "3", "5", 1))
		a.waitLogFrom(from, "patched other(int) in first, app")
		a.sh("sh", "build.sh")
		a.sh(strings.Fields(link)...)
		restart := func() {
			t.Helper()
			from := len(a.snapshot(&a.log))
			if said, err := a.hccArgs("restart", "-pid", strings.Fields(pid)[0]); err != nil {
				t.Fatalf("%v: %s", err, said)
			}
			_, pid, _ = strings.Cut(a.waitLogFrom(from, "app: restarted"), "pid ")
		}
		restart()
		from = len(a.snapshot(&a.log))
		a.write("empty.cpp", empty+"inline int unused;\n")
		a.waitLogFrom(from, "app: empty.cpp: "+unknown)
		restart()
	})
}
