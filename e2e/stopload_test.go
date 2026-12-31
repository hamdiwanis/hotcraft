package e2e

import (
	"os"
	"path/filepath"
	"runtime"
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
	if runtime.GOOS == "darwin" { // hcc doesn't need the loader's lock there
		a.waitLog("patched step()")
	} else {
		a.waitLog("the program is loading a library")
	}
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

// The program starts to load a library after hcc has looked at its libraries.
func TestHookWhileLoading(t *testing.T) {
	t.Parallel()
	include, err := filepath.Abs("../include")
	if err != nil {
		t.Fatal(err)
	}
	a := scratch(t, map[string]string{"main.cpp": `#include "hotcraft.h"
#include <cstdio>
#include <dlfcn.h>
#include <thread>
#include <unistd.h>
int library();
int step() { return 1; }
HOTCRAFT_BEFORE_PATCH(a) {
	std::thread([] { dlopen("DIR/late.so", RTLD_NOW); }).detach();
	usleep(200000);
}
int main() {
	for (;; usleep(5000)) {
		printf("step=%d library=%d\n", step(), library());
		fflush(stdout);
	}
}
`, "library.cpp": "#include \"hotcraft.h\"\nHOTCRAFT_BEFORE_PATCH(b) {}\nint library() { return 1; }\n",
		"late.cc": "#include <unistd.h>\n__attribute__((constructor)) static void hold() { while (access(\"DIR/go\", F_OK)) usleep(5000); }\n"})
	with := "CXX -g -O0 -fPIC -pthread -I" + include
	a.sh(env("CXX", "c++"), "-shared", "-fPIC", "-o", "late.so", "late.cc")
	a.made("", with+" -o main.o -c main.cpp", with+" -o library.o -c library.cpp", with+" -shared -o liblibrary.so library.o", with+" -o app main.o DIR/liblibrary.so")
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.change("main.cpp", "return 1;", "return 2;")
	a.waitLog("the program is loading a library")
	a.touch("go")
	a.waitLog("patched step()")
	a.want(a.next(), "step", "2")
}

func TestCrashLoading(t *testing.T) {
	t.Parallel()
	a := buildLate(t)
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	pid := a.next()["pid"]
	a.patched(a.edit("main.cpp", "return 0;", null+" return 0;"), "called()")
	a.touch("load")
	if runtime.GOOS == "darwin" {
		a.waitLog("It waits. The next save goes on from here")
		a.edit("main.cpp", null, "")
		a.loaded()
		a.patched(a.edit("main.cpp", "return 1;", "return 2;"), "step()")
		a.want(a.next(), "step", "2", "pid", pid)
		return
	}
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
			step, why := "1", "main.cpp is newer than the running program"
			if runtime.GOOS == "darwin" {
				step, why = "2", "step(). Only that one knew what the program runs now"
			}
			a.want(a.next(), "step", step, "pid", itoa(cmd.Process.Pid))
			a.attach(cmd)
			a.turnedAway(why)
		})
	}
}

func TestStopAttachUnread(t *testing.T) {
	t.Parallel()
	a := build(t, "app")
	cmd := a.alone(a.dir)
	a.unread(func() { a.attach(cmd) })
	a.cmd.Process.Signal(syscall.SIGINT)
	a.endsWithin(3*time.Minute+wait(), 0) // lldb may take so long, and nothing stops it halfway
	a.leavesNothing()
	a.done = make(chan error, 1) // the program goes on
	a.want(a.next(), "pid", itoa(cmd.Process.Pid))
}

// The agent already waits for the loader's lock when the thread that holds it crashes.
func TestCrashUnheard(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux calls a function while it holds that lock")
	}
	t.Parallel()
	a := startProgram(t, "crash")
	crash := strings.Replace(whileListing, null, `while (access("`+a.dir+`/crash", F_OK)) usleep(5000); `+null, 1)
	a.patched(a.edit("main.cpp", "const char *title() {", crash+"\tdl_iterate_phdr(each, nullptr);"), "title()", "*")
	a.change("main.cpp", "a / b", "a / b + 0")
	a.waitLog("goes through the list of them")
	a.touch("crash")
	a.ends(139)
}
