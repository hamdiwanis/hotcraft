package e2e

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// Something in each file also refers to the middle of the constant that
// changes. The values after the edit are those of a new build.
func TestMiddleOfConstant(t *testing.T) {
	t.Parallel()
	const main = `#include <stdio.h>
#include <unistd.h>
extern "C" void show(void);
int main() { setvbuf(stdout, 0, _IOLBF, 0); for (;;) { show(); usleep(40000); } }
`
	const color = `#include <stdio.h>
constexpr float kR = 0.5f, kG = 0.25f, kB = 0.125f, kA = 3.0f;
struct Col { float c[4]; };
__attribute__((noinline)) void tint(Col &x) { x.c[0] *= kR; x.c[1] *= kG; x.c[2] *= kB; x.c[3] *= kA; }
__attribute__((noinline)) float alpha(float a) { return a * kA; }
extern "C" void show() { Col c{{1, 1, 1, 1}}; asm volatile("" :: "r"(&c) : "memory"); tint(c); printf("tint=%g,%g,%g,%g alpha=%g\n", c.c[0], c.c[1], c.c[2], c.c[3], alpha(1)); }
`
	const text = `#include <stdio.h>
#define LIT "abc\0def"
__attribute__((noinline)) int sum(const char *p, int n) { int s = 0; for (int i = 0; i < n; i++) s = s * 31 + p[i]; return s; }
__attribute__((noinline)) int f(void) { return sum(LIT, 8); }
__attribute__((noinline)) const char *g(void) { return LIT + 4; }
void show(void) { printf("f=%d g=%s\n", f(), g()); }
`
	const list = `#include <stdio.h>
#include <string.h>
#define NAMES "red\0green\0blue\0"
__attribute__((noinline)) int all(void) { int n = 0; for (const char *p = NAMES; *p; p += strlen(p) + 1) n = n * 10 + (int)strlen(p); return n; }
__attribute__((noinline)) const char *last(void) { return NAMES + 10; }
void show(void) { printf("all=%d last=%s\n", all(), last()); }
`
	const loop = `#include <stdio.h>
__attribute__((noinline)) float all(const float *a) {
  float v[8] = {1, 2, 3, 4, 5, 6, 7, 8}, s = 0;
  for (int i = 0; i < 8; i++) s += v[i] * a[i];
  return s;
}
__attribute__((noinline)) float twice(float a) { return a * 2; }
void show(void) { float a[8] = {1, 1, 1, 1, 1, 1, 1, 1}; asm volatile("" :: "r"(a) : "memory"); printf("all=%g twice=%g\n", all(a), twice(1)); }
`
	for _, c := range []struct {
		name, file, text, old, new, was, now string
		options                              []string
	}{
		{"numbers", "a.cpp", color, "kA = 3.0f", "kA = 7.0f", "tint=0.5,0.25,0.125,3 alpha=3", "tint=0.5,0.25,0.125,7 alpha=7", []string{"-O0", "-O2"}},
		{"text", "a.c", text, "0def", "0xyz", "f=1167290745 g=def", "f=1167906405 g=xyz", []string{"-O0", "-O2"}},
		{"list", "a.c", list, "0blue", "0black", "all=354 last=blue", "all=355 last=black", []string{"-O0", "-O2"}},
		{"loop", "a.c", loop, "7, 8}", "7, 9}", "all=36 twice=2", "all=37 twice=2", []string{"-O2", "-O3 -mavx2 -mfma"}},
	} {
		for _, o := range c.options {
			t.Run(c.name+o, func(t *testing.T) {
				t.Parallel()
				if info, _ := os.ReadFile("/proc/cpuinfo"); strings.Contains(o, "avx2") && (runtime.GOARCH != "amd64" || !strings.Contains(string(info), " avx2 ")) {
					t.Skip("the processor has no AVX2")
				}
				a := buildFiles(t, map[string]string{"main.cpp": main, c.file: c.text}, func(string) []string { return append(strings.Fields(o), "-g") })
				a.start(os.Getenv("HOTCRAFT_FAST"), nil)
				a.want(a.next(), pairs(c.was)...)
				if said := a.edit(c.file, c.old, c.new); !strings.HasPrefix(said, "hcc ✓ patched") {
					t.Fatal(said)
				}
				a.want(a.next(), pairs(c.now)...)
			})
		}
	}
}

// One more text changes only the function that has it, and a running loop with
// other texts goes on in the new code.
func TestTextAdded(t *testing.T) {
	t.Parallel()
	const main = `#include <stdio.h>
#include <unistd.h>
__attribute__((noinline)) const char *other(void) { return "other"; }
__attribute__((noinline)) const char *third(void) { return "third"; }
int main(void) {
  for (int tick = 1;; tick++) {
    printf("tick=%d other=%s third=%s ", tick, other(), third());
    puts("end=1");
    fflush(stdout);
    usleep(20000);
  }
}
`
	for _, o := range []string{"", "-fno-merge-constants", "-fsanitize=address"} {
		t.Run("options"+o, func(t *testing.T) {
			t.Parallel()
			if clang(t) && o == "-fno-merge-constants" {
				t.Skip("clang doesn't have the option")
			}
			a := buildFiles(t, map[string]string{"main.c": main}, func(string) []string { return append(strings.Fields(o), "-g", "-O0") })
			a.start(os.Getenv("HOTCRAFT_FAST"), nil)
			a.patched(a.edit("main.c", `{ return "other"; }`, `{ fputs("one=1 ", stdout); return "another"; }`), "other")
			a.want(a.next(), "other", "another", "third", "third")
			if o == "-fsanitize=address" {
				return // main keeps its old code
			}
			said := a.edit("main.c", `    puts("end=1");`, `    printf("more=%s ", "text");
    puts("end=1");`)
			a.patched(said, "main")
			a.want(a.next(), "more", "text", "end", "1")
		})
	}
}

func pairs(line string) (out []string) {
	for _, f := range strings.Fields(line) {
		k, v, _ := strings.Cut(f, "=")
		out = append(out, k, v)
	}
	return out
}
