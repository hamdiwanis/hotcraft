package link

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// The code that calls several startup functions is made by hand. This runs
// it, with an emulator if it's for another CPU and there is one.
func TestSequence(t *testing.T) {
	for _, c := range []struct {
		arch, cc, run string
		make          func([]uint64) []byte
	}{
		{"amd64", "x86_64-linux-gnu-gcc", "qemu-x86_64-static", sequenceX86},
		{"arm64", "aarch64-linux-gnu-gcc", "qemu-aarch64-static", sequenceARM64},
	} {
		t.Run(c.arch, func(t *testing.T) {
			if c.arch == runtime.GOARCH {
				c.cc, c.run = "cc", ""
			}
			if _, err := exec.LookPath(c.cc); err != nil {
				t.Skip(err)
			}
			for n := range 4 {
				dir := t.TempDir()
				src := `
#include <stdio.h>
#include <stdint.h>
#include <string.h>
#include <sys/mman.h>
static unsigned char code[] = {CODE};
static int seen;
#define F(n) static int f##n(int a, char *b, char *c) { double d = a; seen = seen * 10 + n; printf("%d%s%s%.0f ", n, b, c, d); return n; }
F(1) F(2) F(3)
int main(void) {
	int (*to[])(int, char *, char *) = {f1, f2, f3};
	for (int i = 0; i < N; i++) {
		uint64_t mark = 0x1111111111111111u * (unsigned)(i + 1), at = (uint64_t)(uintptr_t)to[i];
		for (size_t j = 0; j + 8 <= sizeof code; j++)
			if (!memcmp(code + j, &mark, 8)) memcpy(code + j, &at, 8);
	}
	void *p = mmap(0, 4096, PROT_READ | PROT_WRITE | PROT_EXEC, MAP_PRIVATE | MAP_ANON, -1, 0);
	memcpy(p, code, sizeof code);
	__builtin___clear_cache(p, (char *)p + 4096);
	int r = ((int (*)(int, char *, char *))p)(7, "b", "c");
	printf("%d %d\n", N ? r : 0, seen);
}
`
				var to []uint64
				for i := range n {
					to = append(to, 0x1111111111111111*uint64(i+1))
				}
				var bytes []string
				for _, b := range c.make(to) {
					bytes = append(bytes, strconv.Itoa(int(b)))
				}
				src = strings.NewReplacer("CODE", strings.Join(bytes, ","), "N ", strconv.Itoa(n)+" ", "N;", strconv.Itoa(n)+";").Replace(src)
				file, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
				if err := os.WriteFile(file, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
				if out, err := exec.Command(c.cc, "-static", "-o", exe, file).CombinedOutput(); err != nil {
					t.Skipf("%v\n%s", err, out)
				}
				args := []string{exe}
				if c.run != "" {
					args = []string{c.run, exe}
				}
				out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
				want := []string{"0 0\n", "1bc7 1 1\n", "1bc7 2bc7 2 12\n", "1bc7 2bc7 3bc7 3 123\n"}[n]
				if err != nil || string(out) != want {
					t.Errorf("%d functions: %v, printed %q, want %q", n, err, out, want)
				}
			}
		})
	}
}
