package e2e

import "testing"

const manners = `#include <cstdint>
#include <cstdio>
#include <string>
#include <sys/mman.h>
#include <sys/prctl.h>
#include <unistd.h>
int scale(int n) { return n * 2; }
int shift(int n) { return n + 1; }
int main(int argc, char **argv) {
  std::string how = argc > 1 ? argv[1] : "";
  uintptr_t page = uintptr_t(shift) & -4096;
  if (how == "writable" && mprotect((void *)page, 8192, PROT_READ | PROT_WRITE | PROT_EXEC)) return 1;
  if (how == "no new code" && prctl(65 /* PR_SET_MDWE */, 1, 0, 0, 0)) return 1;
  for (int n = 1;; n++) {
    if (how == "writable") *(volatile char *)shift = *(volatile char *)shift;
    std::printf("n=%d pid=%d scale=%d shift=%d\n", n, getpid(), scale(1), shift(1));
    std::fflush(stdout);
    usleep(20000);
  }
}
`

func buildManners(t *testing.T) *app {
	t.Helper()
	return buildFiles(t, map[string]string{"main.cpp": manners}, func(string) []string { return []string{"-g", "-O0"} })
}

func startManners(t *testing.T, how string) (*app, state) {
	t.Helper()
	a := buildManners(t)
	a.start("", nil, how)
	return a, a.next()
}

func TestWritableCode(t *testing.T) {
	t.Parallel()
	a, first := startManners(t, "writable")
	a.patched(a.edit("main.cpp", "n * 2", "n * 20"), "scale(int)")
	a.want(a.next(), "scale", "20", "shift", "2", "pid", first["pid"])
	a.patched(a.edit("main.cpp", "n + 1", "n + 2"), "shift(int)")
	a.want(a.next(), "scale", "20", "shift", "3", "pid", first["pid"])
}

func TestNoNewCode(t *testing.T) {
	t.Parallel()
	a, first := startManners(t, "no new code")
	for range 2 {
		a.refused(a.edit("main.cpp", "n * 2", "n * 20"), "the program doesn't allow new code in its memory")
		a.want(a.next(), "scale", "2", "pid", first["pid"])
		a.edit("main.cpp", "n * 20", "n * 2")
	}
	a = buildManners(t)
	a.startBuild("no new code")
	a.want(a.restarted(a.next(), "main.cpp", "n * 2", "n * 20"), "scale", "20")
}
