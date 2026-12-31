package e2e

import (
	"os"
	"strings"
	"testing"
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
