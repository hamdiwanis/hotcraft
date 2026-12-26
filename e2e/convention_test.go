package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// A loop that runs calls a function in the old way, so it can't get the new
// code of one that takes its parameters from other registers.
func TestCallingConvention(t *testing.T) {
	t.Parallel()
	if runtime.GOARCH != "amd64" {
		t.Skip("arm64 has no other one for these parameters")
	}
	a := buildFiles(t, map[string]string{
		"f.h": "#define WAY\nWAY int f(int a, int b);\n",
		"f.c": "#include \"f.h\"\nWAY int f(int a, int b) { return a * 10 + b; }\n",
		"main.c": `#include "f.h"
#include <stdio.h>
#include <unistd.h>
int once(int n) { return f(n, 4); }
int main(void) {
	int (*p)(int, int) WAY = f;
	for (int n = 1, i = 1; i > 0; i++) {
		char v[n + i % 2];
		v[0] = 0;
		printf("tick=%d f=%d p=%d once=%d\n", i, f(1, 2) + v[0], p(1, 3), once(1));
		fflush(stdout);
		usleep(5000);
	}
}
`}, func(string) []string { return []string{"-g", "-O0"} })
	a.start(os.Getenv("HOTCRAFT_FAST"), nil)
	a.want(a.next(), "f", "12", "p", "13", "once", "14")
	for _, way := range []string{"__attribute__((ms_abi))", "__attribute__((regcall))", "__attribute__((sysv_abi))"} {
		said := a.edit("f.h", "#define WAY\n", "#define WAY "+way+"\n")
		if !a.blind(said) && !strings.Contains(said, "main is running, and its old code doesn't go with the new") && (way == "__attribute__((ms_abi))" || strings.Contains(said, "patched f,")) {
			t.Errorf("%s: not refused: %s", way, said)
		}
		for range 20 {
			a.want(a.next(), "f", "12", "p", "13", "once", "14")
		}
		a.edit("f.h", "#define WAY "+way+"\n", "#define WAY\n")
	}
}
