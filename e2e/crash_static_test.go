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
int later() { static int v = atoi("4") + 3; return v; }
int thread_later() { static thread_local int v = atoi("4") + 3; return v; }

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
			if (!strcmp(argv[2], "later")) got = later() * 100 + thread_later();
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

// Only the old code computes the value.
func TestStaticConstant(t *testing.T) {
	t.Parallel()
	a := buildFiles(t, map[string]string{"main.cpp": statics}, func(string) []string { return []string{"-g", "-O0"} })
	a.start("", nil, filepath.Join(a.dir, "begin"), "later")
	before := a.next()
	const old, fresh = `static int v = atoi("4") + 3; return v;`, `static int v = 9; return v;`
	a.refused(a.edit("main.cpp", old, fresh), "the initial value of later()::v is a constant now, and the program hasn't set it up yet")
	a.edit("main.cpp", fresh, old)
	const oldThread, freshThread = `static thread_local int v = atoi("4")`, `static thread_local int v = 4`
	a.refused(a.edit("main.cpp", oldThread, freshThread), "the initial value of thread_later()::v is a constant now, and threads that haven't used it yet wouldn't get it")
	a.edit("main.cpp", freshThread, oldThread)
	a.touch("begin")
	a.want(a.next(), "pid", before["pid"], "got", "707")
	a.patched(a.edit("main.cpp", old, fresh), "later()")
	a.waitLog("kept the current value of later()::v")
	a.want(a.next(), "pid", before["pid"], "got", "707")
}
