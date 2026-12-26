package e2e

import (
	"path/filepath"
	"testing"
)

const statics = `#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <unistd.h>

static int *from;

int local() { static int v = *from + 3; return v; }
inline int shared() { static int v = *from + 3; return v; }
int second() { static int u = atoi("4"); static int v = *from + u; return v; }
int done() { static int v = atoi("4"); return v + *from; }
int of_thread() { static thread_local int v = *from + 3; return v; }
int patched() { return 7; }

int main(int, char **argv) {
	for (int tick = 1;; tick++) {
		int got = 0;
		if (!access(argv[1], F_OK)) {
			if (!strcmp(argv[2], "local")) got = local();
			if (!strcmp(argv[2], "shared")) got = shared();
			if (!strcmp(argv[2], "second")) got = second();
			if (!strcmp(argv[2], "done")) got = done();
			if (!strcmp(argv[2], "of_thread")) got = of_thread();
			if (!strcmp(argv[2], "patched")) got = patched();
		}
		printf("tick=%d pid=%d got=%d\n", tick, getpid(), got);
		fflush(stdout);
		usleep(4000);
	}
}
`

// Whoever comes next would wait for ever until the variable is there.
func TestCrashStatic(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, broken, fixed string }{
		{"local", "", ""},
		{"shared", "", ""},
		{"second", "", ""},
		{"patched", "static int v = *from + 3; return v;", ""},
		{"done", "return v + *from;", "return v + 3;"},
		{"of_thread", "static thread_local int v = *from + 3;", "static thread_local int v = atoi(\"4\") + 3;"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.cpp": statics}, func(string) []string { return []string{"-g", "-O0"} })
			begin := filepath.Join(a.dir, "begin")
			a.start("", nil, begin, c.name)
			before := a.next()
			if c.name == "patched" {
				a.patched(a.edit("main.cpp", "return 7;", c.broken), "patched()")
			}
			a.touch("begin")
			if c.fixed == "" {
				a.ends(139)
				a.waitLog("It can't go on: " + c.name + "() was just creating a static variable")
				return
			}
			a.waitLog("It waits")
			a.matches(a.goesOn(c.broken, c.fixed), c.name+`\(\) runs again`)
			a.want(a.next(), "pid", before["pid"], "got", "7")
		})
	}
}
