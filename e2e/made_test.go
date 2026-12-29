package e2e

import (
	"os"
	"strings"
	"testing"
)

const madeMain = `#include <stdio.h>
#include <unistd.h>
extern "C" void show(long);
int main() { setvbuf(stdout, 0, _IOLBF, 0); for (long tick = 1;; tick++) { printf("tick=%ld ", tick); show(tick); usleep(20000); } }
`

// eachMade runs a test for C and C++, with and without optimisation.
func eachMade(t *testing.T, files map[string]string, test func(t *testing.T, a *app, file string)) {
	for _, ext := range []string{".c", ".cpp"} {
		for _, o := range []string{"-O0", "-O2"} {
			t.Run(ext[1:]+o, func(t *testing.T) {
				t.Parallel()
				all := map[string]string{"main.cpp": madeMain}
				for n, text := range files {
					if strings.HasSuffix(n, ".c") {
						if n = strings.TrimSuffix(n, ".c") + ext; ext == ".cpp" {
							text = strings.Replace(text, "void show(long", `extern "C" void show(long`, 1)
						}
					}
					all[n] = text
				}
				a := buildFiles(t, all, func(string) []string { return []string{"-g", o} })
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				test(t, a, "a"+ext)
			})
		}
	}
}

func (a *app) keeps(said string, pairs ...string) {
	a.t.Helper()
	if !strings.HasPrefix(said, "hcc ✓ patched") && !strings.Contains(said, "no function changed") {
		a.t.Fatal(said)
	}
	a.want(a.next(), pairs...)
}

// The variables have one name, and what tells them apart isn't in the first line of
// the macro calls.
func TestMacrosOverSeveralLines(t *testing.T) {
	t.Parallel()
	const ones, thousands = "\tCOUNT(\n\t\tones, 1);\n", "\tCOUNT(\n\t\tthousands,\n\t\t1000);\n"
	eachMade(t, map[string]string{"a.c": `#include <stdio.h>
#define COUNT(slot, by) do { static long hits; slot = hits += (by); } while (0)
void show(long t) {
	long ones, thousands;
` + ones + thousands + `	printf("ones=%ld thousands=%ld v=%d\n", ones - t, thousands / 1000 - t, 0);
}
`}, func(t *testing.T, a *app, file string) {
		a.want(a.next(), "ones", "0", "thousands", "0")
		a.refused(a.edit(file, ones+thousands, thousands+ones), "it isn't clear which is which now")
		a.want(a.next(), "ones", "0", "thousands", "0")
		a.edit(file, thousands+ones, ones+thousands)
		a.keeps(a.edit(file, "\t\t1000);", "\t\t1000 * 1);", "- t, 0)", "- t, 1)"), "ones", "0", "thousands", "0", "v", "1")
		a.keeps(a.edit(file, "COUNT(\n\t\tones", "COUNT(ones", "- t, 1)", "- t, 2)"), "ones", "0", "thousands", "0", "v", "2")
	})
}
