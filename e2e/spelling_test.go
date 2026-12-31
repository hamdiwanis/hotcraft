package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSpelledLanguage changes a class that only a library without debug
// information describes, in a .c file that the build compiles as C++.
func TestSpelledLanguage(t *testing.T) {
	const header = "struct K { virtual int f(); int a; };\nK *make();\n"
	const program = `#include "k.h"
#include <stdio.h>
#include <unistd.h>

int g(K *k) { return k->a; }

int main() {
  K *k = make();
  for (int tick = 1;; tick++) {
    printf("tick=%d a=%d\n", tick, g(k));
    fflush(stdout);
    usleep(5000);
  }
}
`
	all := map[string]string{"joined": "-xc++", "long": "--language=c++", "words": "-x c++", "compiler": "", "script": ""}
	if !strings.Contains(env("CC", "cc"), "clang") && runtime.GOOS == "linux" {
		all["reduced"] = "-xc++ -femit-struct-debug-baseonly"
	}
	for name, options := range all {
		t.Run(name, func(t *testing.T) {
			cc := env("CC", "cc")
			if options == "" {
				cc = env("CXX", "c++")
			}
			dir := tempDir(t)
			if name == "script" {
				script := "#!/bin/sh\nexec " + cc + " \"$@\"\n"
				if cc = filepath.Join(dir, "mycc"); os.WriteFile(cc, []byte(script), 0o755) != nil {
					t.Fatal("no script")
				}
			}
			t.Setenv("CC", cc)
			for name, text := range map[string]string{"k.h": header, "k.cpp": "#include \"k.h\"\nint K::f() { return a; }\nK *make() { K *k = new K; k->a = 7; return k; }\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			(&app{t: t, dir: dir}).sh(env("CXX", "c++"), "-c", "k.cpp", "-o", "k.o")
			os.Remove(filepath.Join(dir, "k.cpp"))
			a := buildIn(t, dir, map[string]string{"main.c": program, "k.h": header}, func(name string) []string {
				if name == "" {
					return []string{"k.o"}
				}
				return append([]string{"-g", "-O0"}, strings.Fields(options)...)
			})
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.want(a.next(), "a", "7")
			if said := a.edit("k.h", "int a;", "int z; int a;"); !strings.Contains(said, "not patched") || !strings.Contains(said, "the layout of K changed") {
				t.Errorf("said %q", said)
			}
			a.next()
			a.want(a.next(), "a", "7")
		})
	}
}

// TestResponseFile has a backslash in quotes, which most compilers read in another way
// than a shell, and a file that names another one from the folder of the command.
func TestResponseFile(t *testing.T) {
	a := buildFiles(t, map[string]string{
		"flags/all.rsp":  "-g -O0 @flags/more.rsp\n",
		"flags/more.rsp": `'-DRE="[\\n]"' "-DTWO=\"\\t\""`,
		"main.c": `#include <stdio.h>
#include <unistd.h>

static void show(int tick) {
  const char *re = RE, *two = TWO;
  printf("tick=%d word=%s re=%d two=%d\n", tick, "first", re[1], two[0]);
}

int main() {
  for (int tick = 1;; tick++) {
    show(tick);
    fflush(stdout);
    usleep(5000);
  }
}
`}, func(name string) []string {
		if name == "" {
			return nil
		}
		return []string{"@flags/all.rsp"}
	})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	built := a.next() // gcc 15 reads it as a shell does
	a.want(built, "word", "first", "two", "9")
	a.patched(a.edit("main.c", `"first"`, `"second"`), "show")
	a.next()
	a.want(a.next(), "word", "second", "re", built["re"], "two", "9")
}
