package e2e

import (
	"debug/elf"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const firstConst = `#include <stdio.h>
#include <unistd.h>
static const char *const names[] = {"two"};
static const char *name(int n) { return names[n - 1]; }
__attribute__((constructor)) static void first(void) {}
int main(int argc, char **argv) {
	STORE;
	for (;;) {
		usleep(3000);
		printf("pid=%d name=%s\n", (int)getpid(), name(argc));
		fflush(stdout);
	}
}
`

// While main runs, glibc keeps the end of the list of startup functions on the
// stack. lld puts the first constant there. The program may point to it, too.
func TestFirstConst(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ld.lld"); err != nil {
		t.Skip("no lld")
	}
	for name, store := range map[string]string{"free": "", "in argv": "argv[0] = (char *)names"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := buildFiles(t, map[string]string{"main.c": strings.Replace(firstConst, "STORE", store, 1)}, func(name string) []string {
				if name == "" {
					return []string{"-pie", "-fuse-ld=lld"}
				}
				return []string{"-g", "-O0", "-fPIE"}
			})
			e, err := elf.Open(filepath.Join(a.dir, "app"))
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			syms, _ := e.Symbols()
			i := slices.IndexFunc(syms, func(s elf.Symbol) bool { return s.Name == "names" })
			if s := e.Section(".init_array"); i < 0 || s == nil || syms[i].Value != s.Addr+s.Size {
				t.Fatal("lld puts the constant elsewhere")
			}
			a.start("", nil)
			pid := a.next()["pid"]
			said := a.edit("main.c", `"two"`, `"three"`)
			if store != "" {
				if !strings.Contains(said, "not patched") || !strings.Contains(said, "the program has stored a pointer to names, which changed") {
					t.Errorf("argv points to it, but: %s", said)
				}
				return
			}
			a.patched(said, "name")
			a.poll("the new name", func() bool { return a.next()["name"] == "three" })
			a.want(a.next(), "pid", pid)
		})
	}
}
