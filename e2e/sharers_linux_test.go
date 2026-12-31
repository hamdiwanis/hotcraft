package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sharersMain = `#define _GNU_SOURCE
#include <sched.h>
#include <signal.h>
#include <spawn.h>
#include <stdio.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/wait.h>
#include <unistd.h>

int value(void);
extern char **environ;
static char stack[1 << 16];
static volatile int seen;

static int child(void *brief) {
	prctl(PR_SET_PDEATHSIG, SIGKILL);
	for (int i = 0; brief ? i < 200 : access("leave", F_OK); i++) {
		seen = value();
		usleep(1000);
	}
	return 0;
}

int main(int argc, char **argv) {
	setvbuf(stdout, 0, _IOLBF, 0);
	int spawns = argc > 1 && !strcmp(argv[1], "spawns"), often = argc > 1 && !spawns, pid = 0;
	if (!spawns) pid = clone(child, stack + sizeof stack, CLONE_VM | SIGCHLD, often ? stack : 0);
	for (int tick = 0;; tick++) {
		printf("tick=%d pid=%d child=%d value=%d seen=%d\n", tick, getpid(), pid, value(), seen);
		if (spawns) {
			char *args[] = {"true", 0};
			pid_t made;
			if (!posix_spawnp(&made, args[0], 0, 0, args, environ)) waitpid(made, 0, 0);
		} else if (pid && waitpid(pid, 0, WNOHANG) == pid) {
			pid = 0;
			if (often) {
				usleep(100000);
				pid = clone(child, stack + sizeof stack, CLONE_VM | SIGCHLD, stack);
			}
		}
		usleep(5000);
	}
}
`

// sharers runs a test with each way to stop the threads.
func sharers(t *testing.T, args []string, test func(a *app, first state)) {
	t.Parallel()
	for name, env := range map[string]string{"ptrace": "HOTCRAFT_PAUSE=", "signals": "HOTCRAFT_PAUSE=signals"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.c": sharersMain, "value.c": "int value(void) { return 1; }\n"},
				func(string) []string { return []string{"-g", "-O0"} })
			a.env, a.cwd = append(a.env, env), a.dir
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, args...)
			test(a, a.next())
		})
	}
}

// A process made with clone(CLONE_VM) runs the program's code, but isn't one of its threads.
func TestSharedMemory(t *testing.T) {
	sharers(t, nil, func(a *app, first state) {
		a.refused(a.edit("value.c", "return 1;", "return 2;"), "process "+first["child"]+" shares the program's memory, and hcc can't stop it")
		a.want(a.next(), "pid", first["pid"], "child", first["child"], "value", "1", "seen", "1")

		if err := os.WriteFile(filepath.Join(a.dir, "leave"), nil, 0o600); err != nil {
			a.t.Fatal(err)
		}
		a.poll("the other process to end", func() bool { return a.next()["child"] == "0" })
		a.patched(a.edit("value.c", "return 2;", "return 3;"), "value")
		a.want(a.next(), "pid", first["pid"], "value", "3")
	})
}

// One that comes after the patch has it.
func TestSharedMemoryBriefly(t *testing.T) {
	sharers(t, []string{"often"}, func(a *app, first state) {
		a.editsValue(first)
		for _, l := range a.snapshot(&a.log) {
			if strings.Contains(l, "old code") {
				a.t.Error(l)
			}
		}
	})
}

// posix_spawn shares the memory too, until the other program starts.
func TestSharedMemorySpawn(t *testing.T) {
	sharers(t, []string{"spawns"}, (*app).editsValue)
}

func (a *app) editsValue(first state) {
	for i := range 5 {
		a.patched(a.edit("value.c", "return "+itoa(i+1)+";", "return "+itoa(i+2)+";"), "value")
		a.want(a.next(), "pid", first["pid"], "value", itoa(i+2))
	}
}
