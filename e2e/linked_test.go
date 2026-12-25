package e2e

import (
	"os"
	"path/filepath"
	"testing"
)

// The header a.h is included through a link, and includes "../c.h", which is
// beside the folder that the link leads to.
func TestLinkedHeaders(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{
		"lib/inc/a.h": "#include \"../c.h\"\n",
		"lib/c.h":     "enum { STEP = 1 };\n",
		"c#$/d.h":     "enum { SIDE = 1 };\n",
		"user.cpp":    "#include \"lib/inc/a.h\"\n#include \"c#$/d.h\"\nint user() { return STEP * 10 + SIDE; }\n",
		"other.cpp":   "#include \"lib/c.h\"\nint other() { return STEP; }\n",
		"main.cpp": `#include <cstdio>
#include <unistd.h>
int user();
int other();
int main() {
	for (int tick = 1;; tick++) {
		printf("tick=%d user=%d other=%d\n", tick, user(), other());
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	if err := os.Symlink("lib/inc", filepath.Join(a.dir, "inc")); err != nil {
		t.Fatal(err)
	}
	a.rewrite("user.cpp", "lib/inc/a.h", "inc/a.h")
	a.sh("sh", "build.sh")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.patched(a.edit("lib/c.h", "STEP = 1", "STEP = 2"), "user(), other()")
	a.want(a.next(), "user", "21", "other", "2")
	a.patched(a.edit("c#$/d.h", "SIDE = 1", "SIDE = 2"), "user()")
	a.want(a.next(), "user", "22", "other", "2")
}
