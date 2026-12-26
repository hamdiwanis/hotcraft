package agent

import (
	"cmp"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

// limit sets how much memory a program can have.
func limit(t *testing.T, c *Conn, to uint64) {
	t.Helper()
	const addressSpace = 9
	if _, _, e := syscall.Syscall6(syscall.SYS_PRLIMIT64, uintptr(c.PID), addressSpace, uintptr(unsafe.Pointer(&syscall.Rlimit{Cur: to, Max: ^uint64(0)})), 0, 0, 0); e != 0 {
		t.Fatal(e)
	}
}

// Without memory for a request, only that request fails.
func TestNoMemory(t *testing.T) {
	c, _, _ := start(t, door(t), sleeps, nil)
	code := make([]byte, 100000)
	if _, err := c.Thread(); err != nil { // its thread has to run first
		t.Fatal(err)
	}
	limit(t, c, 1)
	for range 2 {
		if err := c.Write(c.FirstPool, code, true); err == nil || !strings.Contains(err.Error(), "can't get more memory") {
			t.Errorf("a request: %v", err)
		}
		if _, err := c.Read(c.Exe, 100000); err == nil || !strings.Contains(err.Error(), "can't get more memory") {
			t.Errorf("an answer: %v", err)
		}
		if _, err := c.Read(c.Exe, 8); err != nil {
			t.Errorf("a small one: %v", err)
		}
	}
	limit(t, c, ^uint64(0))
	if err := c.Write(c.FirstPool, code, true); err != nil {
		t.Error(err)
	}
}

const without = `
#include <dlfcn.h>
#include <stdlib.h>
#include <unistd.h>
void *__libc_malloc(size_t);
volatile int none = 0, load = 0;
void *malloc(size_t n) { return none && n > 5000 ? 0 : __libc_malloc(n); }
int main(void) {
  while (!load) usleep(1000);
  load = dlopen("libresolv.so.2", RTLD_NOW) ? 2 : 3;
  for (;;) pause();
}
`

// The libraries are still the same when there is memory again.
func TestNoMemoryForList(t *testing.T) {
	c, exe, _ := start(t, door(t), without, []string{"-ldl"})
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	was, err := c.Images()
	set := func(name string, to byte) {
		t.Helper()
		if err := errors.Join(err, c.Write(im.Globals[name].Addr+c.Slide, []byte{to}, false)); err != nil {
			t.Fatal(err)
		}
	}
	set("none", 1) // the loader needs less than the list
	set("load", 1)
	for loaded := byte(1); loaded != 2; {
		b, err := c.Read(im.Globals["load"].Addr+c.Slide, 1)
		if err != nil || b[0] == 3 {
			t.Fatal(b, err)
		}
		loaded = b[0]
	}
	if _, err := c.Images(); err == nil || !strings.Contains(err.Error(), "can't get more memory") {
		t.Error(err)
	}
	set("none", 0)
	if is, err := c.Images(); err != nil || len(is) != len(was)+1 || !slices.Equal(is[:len(was)], was) {
		t.Errorf("%v\n%v, before\n%v", err, is, was)
	}
}

// The agent's thread begins once hotcraft lets the program begin.
func TestNoThread(t *testing.T) {
	c, _, _ := start(t, door(t), sleeps, nil, "HOTCRAFT_HOLD=1")
	limit(t, c, 1)
	if err := c.Begin(nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Thread(); err == nil || !strings.Contains(err.Error(), "can't start a thread") {
		t.Error(err)
	}
}

// The library that asks has no path. The one that loaded it has, and the
// loader looks there.
func TestFoldersOfLoader(t *testing.T) {
	dir := t.TempDir()
	libs := filepath.Join(dir, "libs")
	if err := os.Mkdir(libs, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, l := range []struct {
		name, text string
		flags      []string
	}{
		{"plug", "int plug(void) { return 5; }", nil},
		{"b", "#include <dlfcn.h>\n#include <stdio.h>\nvoid load(void) { puts(dlopen(\"libplug.so\", RTLD_NOW) ? \"found\" : dlerror()); }", nil},
		{"a", "void load(void); void ask(void) { load(); }", []string{"-L" + libs, "-lb", "-Wl,--disable-new-dtags,-rpath,$ORIGIN"}},
	} {
		src := filepath.Join(dir, l.name+".c")
		if err := os.WriteFile(src, []byte(l.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), append([]string{"-shared", "-fPIC", "-o", filepath.Join(libs, "lib"+l.name+".so"), src}, l.flags...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	_, exe, end := start(t, door(t), "void ask(void); int main(void) { ask(); return 0; }", []string{"-L" + libs, "-la", "-Wl,--enable-new-dtags,-rpath," + libs + ",-rpath-link," + libs})
	is := end()
	if alone, err := exec.Command(exe).CombinedOutput(); err != nil || is != string(alone) || is != "found\n" {
		t.Errorf("%q, and alone %q, %v", is, alone, err)
	}
}
