package e2e

import (
	"os"
	"testing"
)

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
