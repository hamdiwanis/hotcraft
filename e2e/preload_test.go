package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The person's own libraries, as an allocator or a profiler has them. The one
// that wraps dlopen can't work before its constructor ran.
var preloads = map[string]string{
	"count.c": `#define _GNU_SOURCE
#include <dlfcn.h>
#include <stdlib.h>
static volatile int calls;
int malloc_calls(void) { return calls; }
#ifdef __APPLE__
static void *ours(size_t n) { return calls++, malloc(n); }
__attribute__((used, section("__DATA,__interpose"))) static const void *pair[] = {(const void *)ours, (const void *)malloc};
#else
void *malloc(size_t n) {
	static void *(*next)(size_t);
	if (!next) next = (void *(*)(size_t))dlsym(RTLD_NEXT, "malloc");
	return calls++, next(n);
}
#endif
`,
	"open.c": `#define _GNU_SOURCE
#include <dlfcn.h>
#include <stdlib.h>
static int calls, ready;
int dlopen_calls(void) { return calls; }
#ifdef __APPLE__
static void *ours(const char *f, int mode) { return ready ? calls++, dlopen(f, mode) : (abort(), (void *)0); }
__attribute__((used, section("__DATA,__interpose"))) static const void *pair[] = {(const void *)ours, (const void *)dlopen};
__attribute__((constructor)) static void start(void) { ready = 1; }
#else
static void *(*next)(const char *, int);
void *dlopen(const char *f, int mode) { return ready ? calls++, next(f, mode) : (abort(), (void *)0); }
__attribute__((constructor)) static void start(void) {
	next = (void *(*)(const char *, int))dlsym(RTLD_NEXT, "dlopen");
	ready = 1;
}
#endif
`,
	"main.c": `#define _GNU_SOURCE
#include <dlfcn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/wait.h>
#include <unistd.h>
static int ask(const char *name) {
	int (*f)(void) = (int (*)(void))dlsym(RTLD_DEFAULT, name);
	return f ? f() : -1;
}
static int counted(int n) {
	int before = ask("malloc_calls");
	void *volatile p = malloc(10);
	free(p);
	return ask("malloc_calls") - before + n;
}
int main(int argc, char **argv) {
	const char *list = getenv(LIST);
	void *volatile p = malloc(10);
	free(p);
	if (argc > 1 && !strcmp(argv[1], "child")) return printf("%d,%s\n", ask("malloc_calls") > 0, list ? list : "none") < 0;
	char child[4096] = "";
	int fds[2];
	if (pipe(fds)) return 1;
	if (!fork()) dup2(fds[1], 1), execl(argv[0], argv[0], "child", (char *)0), _exit(1);
	close(fds[1]);
	FILE *f = fdopen(fds[0], "r");
	if (!f || fscanf(f, "%4095s", child) != 1) return 1;
	fclose(f);
	wait(0);
	if (!dlopen(MATH, RTLD_NOW)) return 2;
	for (int tick = 1;; tick++) {
		printf("tick=%d pid=%d counted=%d opened=%d list=%s child=%s\n", tick, (int)getpid(), counted(0), ask("dlopen_calls") > 0, list ? list : "none", child);
		fflush(stdout);
		if (argc > 1) return 0;
		usleep(10000);
	}
}
`,
	"CMakeLists.txt": `cmake_minimum_required(VERSION 3.16)
project(preload C)
set(CMAKE_EXPORT_COMPILE_COMMANDS ON)
add_executable(app main.c)
target_link_libraries(app ${CMAKE_DL_LIBS})
`,
}

// startPreloads returns what checks that the program has them as without hcc,
// and how much an edit has added to the number of calls.
func startPreloads(t *testing.T, options string, launch func(a *app)) (a *app, is func(added int) state) {
	t.Helper()
	a = scratch(t, preloads)
	name, math := "LD_PRELOAD", "libm.so.6"
	if runtime.GOOS == "darwin" {
		name, math = "DYLD_INSERT_LIBRARIES", "/usr/lib/libz.dylib"
	}
	shared := []string{env("CC", "cc"), "-shared", "-fPIC", "-ldl"}
	if runtime.GOOS == "darwin" { // without System Integrity Protection, Apple's own cc gets them too
		shared = append(shared, "-arch", "arm64", "-arch", "arm64e")
	}
	var paths []string
	for _, n := range []string{"count", "open"} {
		a.sh(append(slices.Clone(shared), "-o", library(n), n+".c")...)
		paths = append(paths, filepath.Join(a.dir, library(n)))
	}
	for from, to := range map[string]string{"LIST": `"` + name + `"`, "MATH": `"` + math + `"`} {
		a.write("main.c", strings.ReplaceAll(a.text("main.c"), from, to))
	}
	a.write("build/none", "")
	cc := env("CC", "cc") + " -g -O0 " + options
	a.made("build", cc+" -c ../main.c -o main.o", cc+" -o ../app main.o -ldl")
	a.write("build.sh", "cd '"+a.dir+"/build' && "+cc+" -c ../main.c -o main.o && "+cc+" -o ../app main.o -ldl\n")
	list := strings.Join(paths, ":")
	a.env = []string{name + "=" + list, "ASAN_OPTIONS=verify_asan_link_order=0:detect_leaks=0"}
	// The sanitizer that clang links into a program has its own malloc, which comes first.
	out, said, code := a.once(filepath.Join(a.dir, "app"), "once")
	alone := parse(out)
	if code != 0 || alone["list"] != list || alone["opened"] != "1" || options == "" && (alone["counted"] != "1" || alone["child"] != "1,"+list) {
		t.Fatalf("without hcc: status %d, %v\n%s", code, alone, said)
	}
	launch(a)
	a.waitLog("watching")
	return a, func(added int) state {
		t.Helper()
		st := a.next()
		a.want(st, "counted", itoa(alone.num("counted")+added), "opened", "1", "list", list, "child", alone["child"])
		return st
	}
}

// What the person preloads stays: in the program, after a restart, and in what
// it starts.
func TestPreload(t *testing.T) {
	t.Parallel()
	for name, options := range map[string]string{"plain": "", "address": "-fsanitize=address"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, is := startPreloads(t, options, func(a *app) {
				var flags []string
				if name == "address" {
					flags = []string{"-build", "sh '" + a.dir + "/build.sh'"}
				}
				a.launch(os.Getenv("HOTCRAFT_FAST"), flags, filepath.Join(a.dir, "app"))
			})
			was := is(0)
			a.patched(a.edit("main.c", "- before + n;", "- before + n + 1;"), "counted")
			a.want(is(1), "pid", was["pid"])
			a.says("restart", "restarted · pid ")
			if now := is(1); now["pid"] == was["pid"] {
				t.Errorf("still the old process: %v", now)
			}
		})
	}
}

// The script may change the list, as long as hcc's library stays in it.
func TestPreloadScript(t *testing.T) {
	t.Parallel()
	a, is := startPreloads(t, "", func(a *app) {
		name, own, _ := strings.Cut(a.env[0], "=")
		own1, own2, _ := strings.Cut(own, ":")
		agent := `${` + name + `%%:*}`
		if runtime.GOOS == "darwin" {
			agent = `${` + name + `##*:}`
		}
		a.launch(os.Getenv("HOTCRAFT_FAST"), []string{"-exe", filepath.Join(a.dir, "app")},
			a.script("ours="+agent+"\n"+name+"="+own1+":$ours:"+own2+" ./app &\n"+name+"="+own+":$ours ./app"))
	})
	both := func(added int) {
		t.Helper()
		var pids []string
		a.poll("both instances", func() bool {
			if st := is(added); !slices.Contains(pids, st["pid"]) {
				pids = append(pids, st["pid"])
			}
			return len(pids) == 2
		})
	}
	both(0)
	a.waitLog("app 2: watching")
	a.patched(a.edit("main.c", "- before + n;", "- before + n + 1;"), "counted in app, app 2")
	both(1)
}

func TestPreloadTest(t *testing.T) {
	t.Parallel()
	need(t, "cmake", "ninja")
	_, is := startPreloads(t, "", func(a *app) {
		a.sh("cmake", "-G", "Ninja", "-B", "cmake", "-DCMAKE_BUILD_TYPE=Debug")
		a.begin(os.Getenv("HOTCRAFT_FAST"), "test", "-v", "-p", a.dir+"/cmake", a.dir+"/main.c")
	})
	is(0)
}
