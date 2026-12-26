package e2e

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildLate has a library whose constructor calls the program and returns when the file "load" is gone. The program loads it when the file comes.
func buildLate(t *testing.T) *app {
	t.Helper()
	a := buildFiles(t, map[string]string{"main.cpp": `#include <cstdio>
#include <cstdlib>
#include <dlfcn.h>
#include <string>
#include <unistd.h>

int step() { return 1; }
int called() { return 0; }

int main(int, char **args) {
	setenv("CALLED", std::to_string((long)called).c_str(), 1);
	std::string dir = args[1];
	void *late = nullptr;
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d step=%d\n", tick, getpid(), step());
		fflush(stdout);
		if (!late && !access((dir + "/load").c_str(), F_OK)) late = dlopen((dir + "/late.so").c_str(), RTLD_NOW);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.put("late.x", `#include <stdlib.h>
#include <unistd.h>
__attribute__((constructor)) static void hold(void) { ((int (*)(void))atol(getenv("CALLED")))(); while (!access("`+a.dir+`/load", F_OK)) usleep(5000); }
`)
	a.sh(env("CC", "cc"), "-shared", "-fPIC", "-o", "late.so", "-x", "c", "late.x")
	return a
}

// loading saves while the library is being loaded.
func (a *app) loading() {
	a.t.Helper()
	a.touch("load")
	time.Sleep(100 * time.Millisecond)
	a.change("main.cpp", "return 1;", "return 2;")
	a.waitLog("the program is loading a library")
}

func (a *app) loaded() { os.Remove(a.dir + "/load") }

func TestStopSlowLibrary(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]func(t *testing.T, a *app){
		"goes on": func(t *testing.T, a *app) {
			pid := a.next()["pid"]
			a.loading()
			a.loaded()
			a.waitLog("patched step()")
			a.want(a.next(), "step", "2", "pid", pid)
		},
		"restart": func(t *testing.T, a *app) {
			pid := a.next()["pid"]
			a.loading()
			a.restart()
			a.loaded()
			if st := a.next(); st["step"] != "2" || st["pid"] == pid {
				t.Errorf("not a new program with the change: %v", st)
			}
		},
		"SIGTERM": func(t *testing.T, a *app) {
			a.loading()
			a.cmd.Process.Signal(syscall.SIGTERM)
			a.ends(143)
			a.leavesNothing()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildLate(t)
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
			test(t, a)
		})
	}
}

func TestCrashLoading(t *testing.T) {
	t.Parallel()
	a := buildLate(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.patched(a.edit("main.cpp", "return 0;", null+" return 0;"), "called()")
	a.touch("load")
	a.waitLog("It can't go on: it was called by dlopen, which holds a lock that hcc needs too")
	a.ends(139)
}

func TestStopAttachSlowLibrary(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			a := buildLate(t)
			cmd := a.alone(a.dir)
			a.attach(cmd)
			a.waitLog("watching")
			a.loading()
			at := time.Now()
			a.cmd.Process.Signal(sig)
			a.ends(0)
			if took := time.Since(at); took > wait()/3 {
				t.Errorf("it took %v to end", took)
			}
			a.leavesNothing()
			a.done = make(chan error, 1) // the program goes on
			a.loaded()
			a.want(a.next(), "step", "1", "pid", itoa(cmd.Process.Pid))
			a.attach(cmd)
			a.turnedAway("main.cpp is newer than the running program")
		})
	}
}

// Nobody reads what hcc says, and the pipe is full.
func TestStopAttachUnread(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	cmd := a.alone(a.dir)
	said := a.piped(func() { a.attach(cmd) })
	full, err := os.OpenFile(said.Name(), os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close()
	full.SetWriteDeadline(time.Now().Add(time.Second))
	full.Write(make([]byte, 1<<20))
	a.cmd.Process.Signal(syscall.SIGINT)
	a.ends(0)
	a.leavesNothing()
	a.done = make(chan error, 1) // the program goes on
	a.want(a.next(), "pid", itoa(cmd.Process.Pid))
}

// The agent already waits for the loader's lock when the thread that holds it crashes.
func TestCrashUnheard(t *testing.T) {
	t.Parallel()
	a := startProgram(t, "crash")
	crash := strings.Replace(whileListing, null, `while (access("`+a.dir+`/crash", F_OK)) usleep(5000); `+null, 1)
	a.patched(a.edit("main.cpp", "const char *title() {", crash+"\tdl_iterate_phdr(each, nullptr);"), "title()", "*")
	a.change("main.cpp", "a / b", "a / b + 0")
	a.waitLog("goes through the list of them")
	a.touch("crash")
	a.ends(139)
}
