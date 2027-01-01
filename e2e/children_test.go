package e2e

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// The first one starts itself again when it finds the file "spawn", and goes on as
// itself when it finds "again". A shell that it starts gets hcc's variables too.
const family = `#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>
static int asked(const char *what) { return access(what, F_OK) == 0 && unlink(what) == 0; }
int value(void) { return 1; }
int main(int argc, char **argv) {
	int worker = argc > 1 && !strcmp(argv[1], "worker"), ticks = 0;
	for (;; ticks++, usleep(20000)) {
		printf("tick=%d pid=%d worker=%d value=%d\n", ticks, (int)getpid(), worker, value());
		fflush(stdout);
		while (waitpid(-1, 0, WNOHANG) > 0) {}
		if (worker) continue;
		if (asked("spawn") && !fork()) {
			execl(argv[0], argv[0], "worker", (char *)0);
			_exit(9);
		}
		if (asked("shell") && system("echo hello > said.new; mv said.new said")) return 8;
		if (asked("again")) execv(argv[0], argv);
		if (asked("leave")) return 7;
	}
}
`

// unprotected reports whether this Mac loads hcc's library into its own programs too.
func unprotected() bool {
	out, _ := exec.Command("csrutil", "status").Output()
	return runtime.GOOS == "darwin" && strings.Contains(string(out), "disabled")
}

func buildFamily(t *testing.T) *app {
	t.Helper()
	a := buildFiles(t, map[string]string{"main.c": family}, func(string) []string { return []string{"-g", "-O0"} })
	a.cwd = a.dir
	return a
}

func startFamily(t *testing.T) *app {
	t.Helper()
	a := buildFamily(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-children"})
	return a
}

func TestChildren(t *testing.T) {
	t.Parallel()
	a := startFamily(t)
	first := a.next()["pid"]
	a.patched(a.edit("main.c", "return 1;", "return 2;"), "value")
	if unprotected() {
		a.waitLog("system integrity protection is off")
	} else {
		a.touch("shell")
		a.poll("the shell", func() bool { return a.has("said") })
		if a.logged("system integrity protection") > 0 {
			t.Error("the shell runs, but hcc says that it doesn't")
		}
	}
	a.touch("spawn")
	second := a.watched(0, "app 2: watching")
	if first == second {
		t.Fatalf("%s is both", first)
	}
	a.waitLog("value in app 2")
	a.want(a.of(second), "value", "2", "worker", "1")
	a.patched(a.edit("main.c", "return 2;", "return 3;"), "value in app, app 2")
	a.want(a.of(second), "value", "3")
	a.want(a.of(first), "value", "3", "worker", "0")

	syscall.Kill(a.of(second).num("pid"), syscall.SIGTERM)
	a.waitLog("app 2: the program ended")
	from := len(a.snapshot(&a.log))
	a.touch("spawn")
	third := a.watched(from, "app 2: watching")
	a.poll("the patch in the new one", func() bool { return a.of(third)["value"] == "3" })

	// The worker goes on, and hcc with it.
	a.touch("leave")
	a.waitLog("app: the program ended")
	a.edit("main.c", "return 3;", "return 4;")
	a.poll("the patch", func() bool { return a.of(third)["value"] == "4" })
	pid := a.of(third).num("pid")
	syscall.Kill(pid, syscall.SIGTERM)
	gone(t, pid)
	a.ends(7)
}

// A program that calls exec with itself goes on with all patches.
func TestExecsItself(t *testing.T) {
	t.Parallel()
	a := startFamily(t)
	pid := a.next()["pid"]
	a.patched(a.edit("main.c", "return 1;", "return 2;"), "value")
	for i := range 2 {
		from := len(a.snapshot(&a.log))
		a.touch("again")
		if now := a.watched(from, "started the program again"); now != pid {
			t.Errorf("%d: pid %s, want %s", i, now, pid)
		}
		a.poll("the patch", func() bool { st := a.of(pid); return st["value"] == "2" })
		a.waitLogFrom(from, "patched value")
	}
	a.patched(a.edit("main.c", "return 2;", "return 3;"), "value")
	a.want(a.next(), "value", "3", "pid", pid)
	a.touch("leave")
	a.ends(7)
}

// A restart ends all of them, and builds.
func TestChildrenRestart(t *testing.T) {
	t.Parallel()
	a := buildFamily(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), []string{"-children", "-build", "sh '" + a.dir + "/build.sh'"})
	first := a.next().num("pid")
	a.touch("spawn")
	second := a.of(a.watched(0, "app 2: watching")).num("pid")
	from := len(a.snapshot(&a.log))
	a.edit("main.c", "ticks = 0;", "ticks = 1000000;")
	a.waitLogFrom(from, "restarted · pid")
	gone(t, first)
	gone(t, second)
	if st := a.next(); st.num("tick") < 1000000 {
		t.Errorf("still the old build: %v", st)
	}
	if said := strings.Join(a.snapshot(&a.log)[from:], "\n"); strings.Count(said, "building: ") != 1 {
		t.Errorf("want one build: %s", said)
	}
	a.patched(a.edit("main.c", "return 1;", "return 2;"), "value in app")
}
