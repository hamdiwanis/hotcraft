package agent

import (
	"errors"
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
		if _, err := c.Read(c.FirstPool, 100000); err == nil || !strings.Contains(err.Error(), "can't get more memory") {
			t.Errorf("an answer: %v", err)
		}
		if _, err := c.Read(c.FirstPool, 8); err != nil {
			t.Errorf("a small one: %v", err)
		}
	}
	limit(t, c, ^uint64(0))
	if err := c.Write(c.FirstPool, code, true); err != nil {
		t.Error(err)
	}
}

const without = `
#include <stdlib.h>
#include <unistd.h>
void *__libc_malloc(size_t);
volatile int none = 0;
void *malloc(size_t n) { return none ? 0 : __libc_malloc(n); }
int main(void) { for (;;) pause(); }
`

// The libraries are still the same when there is memory again.
func TestNoMemoryForList(t *testing.T) {
	c, exe, _ := start(t, door(t), without, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	was, err := c.Images()
	for _, none := range []byte{1, 0} {
		if err := errors.Join(err, c.Write(im.Globals["none"].Addr+c.Slide, []byte{none}, false)); err != nil {
			t.Fatal(err)
		}
		if is, err := c.Images(); none == 1 && (err == nil || !strings.Contains(err.Error(), "can't get more memory")) || none == 0 && !slices.Equal(is, was) {
			t.Errorf("%v\n%v, before\n%v", err, is, was)
		}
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
