package e2e

import (
	"runtime"
	"strings"
	"testing"
)

const holes = `#include <stdio.h>
#include <sys/mman.h>
#include <unistd.h>
static char room[4 * 65536] __attribute__((aligned(65536))) = {1};
int size(int n) { return n; }
static int part(void) { return 1; }
int main(int argc, char **argv) {
	mprotect(room + 65536, 65536, PROT_NONE);
	if (argc > 1) munmap(room + 2 * 65536, 65536);
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d part=%d size=%d room=%d\n", tick, (int)getpid(), part(), (int)size(5), room[0]);
		fflush(stdout);
		usleep(10000);
	}
}
`

// The program locks a part of a variable, as one does with the end of its own
// stacks, or even gives it back.
func TestMemoryWithHoles(t *testing.T) {
	t.Parallel()
	for name, args := range map[string][]string{"locked": nil, "gone": {"gone"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.c": holes}, func(string) []string { return []string{"-g", "-O0"} })
			a.start("", nil, args...)
			first := a.next()
			said := a.edit("main.c", "int size(int n) { return n; }", "long size(int n) { return n + 1; }")
			if name == "locked" && runtime.GOOS != "darwin" { // a Mac keeps it from the agent too
				a.patched(said, "size", "*")
			} else if !strings.Contains(said, "not patched") || !strings.Contains(said, "the parameters or the result of size changed, and hcc can't read all of ") {
				t.Errorf("it isn't all there: %s", said)
			} else {
				a.edit("main.c", "long size(int n)", "int size(int n)")
			}
			a.patched(a.edit("main.c", "return 1;", "return 2;"), "part", "*")
			a.poll("the new code", func() bool { st := a.next(); return st["part"] == "2" && st["size"] == "6" })
			a.want(a.next(), "pid", first["pid"], "room", "1")
		})
	}
}
