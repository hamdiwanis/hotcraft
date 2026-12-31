package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

const optionsProgram = `#include <stdio.h>
#include <unistd.h>

static int table[4] = {1, 2, 3, 4};
static int one(int n) { return n; }
static int (*call)(int) = one;
static const char *name(void) { return "first"; }
static int sum(int n) {
  int all = 0;
  for (int i = 0; i < n; i++) all += table[i];
  return all;
}

int main(int argc, char **argv) {
  if (argc > 1 && chdir(argv[1])) return 1;
  for (int tick = 1; access("quit", F_OK); tick++) {
    printf("tick=%d name=%s sum=%d call=%d\n", tick, name(), sum(2), call(4));
    fflush(stdout);
    usleep(5000);
  }
  return 0;
}
`

// TestOptions patches programs built with options that add code of the
// compiler's own, some of which runs at startup and at exit.
func TestOptions(t *testing.T) {
	all := map[string]string{
		"coverage": "--coverage",
		"arcs":     "-fprofile-arcs -ftest-coverage",
		"profile":  "-fprofile-generate",
		"gprof":    "-pg",
		"protect":  "-fstack-protector-all",
	}
	if runtime.GOOS == "linux" && strings.Contains(env("CC", "cc"), "clang") {
		all["memory"] = "-fsanitize=memory"
	}
	for name, options := range all {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.c": optionsProgram}, func(string) []string { return append([]string{"-g", "-O0"}, strings.Fields(options)...) })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
			a.want(a.next(), "name", "first", "sum", "3")
			a.patched(a.edit("main.c", `return "first";`, `return "second";`), "name")
			a.want(a.next(), "name", "second", "sum", "3")
			a.patched(a.edit("main.c", `return "second";`, `return table[3] > 3 ? "third" : "no";`, "return all;", `return all + (int)sizeof "new";`), "name", "sum")
			a.want(a.next(), "name", "third", "sum", "7", "call", "4")
			a.patched(a.edit("main.c", "static const char *name(void) {", "static int two(int n) { return 2 * n; }\nstatic const char *name(void) { call = two;"), "name", "*")
			a.next()
			a.want(a.next(), "name", "third", "call", "8")
			a.touch("quit")
			a.ends(0)
			for _, l := range a.snapshot(&a.log) {
				if strings.Contains(l, "runtime error") || strings.Contains(l, "Sanitizer") {
					t.Error(l)
				}
			}
		})
	}
}
