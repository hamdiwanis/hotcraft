package agent

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const hidesCaller = `
#include <unistd.h>
volatile int there;
__attribute__((noinline)) void waits(void) { for (;; usleep(1000)) there = 1; }
void bare(void);
__asm__(".text\n.globl _bare\n.p2align 2\n_bare:\n.cfi_startproc\n\tstp x29, x30, [sp, #-32]!\n\t.cfi_def_cfa_offset 32\n\t.cfi_offset w30, -24\n\t.cfi_offset w29, -32\n\tbl _waits\n\tldp x29, x30, [sp], #32\n\tret\n\t.cfi_endproc\n");
__attribute__((noinline)) void caller(void) { bare(); there = 2; }
int main(void) { caller(); return there; }
`

// A function that saves where it returns to but leaves the frame pointer as it is,
// as some of the system do, doesn't hide the one that called it.
func TestHiddenCaller(t *testing.T) {
	c, exe, _ := start(t, door(t), hidesCaller, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	for {
		b, err := c.Read(im.Globals["_there"].Addr+c.Slide, 1)
		if err != nil {
			t.Fatal(err)
		} else if b[0] == 1 {
			break
		}
	}
	stacks, err := c.Stacks(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"_waits", "_bare", "_caller", "_main"} {
		k := im.Globals[n]
		from := k.Addr + c.Slide
		if !slices.ContainsFunc(stacks, func(s pause.Stack) bool {
			return slices.ContainsFunc(s.At, func(at uint64) bool { return at > from && at <= from+k.Size })
		}) {
			t.Errorf("no thread is in %s: %v", n, stacks)
		}
	}
}

// While a thread throws and catches, the agent always sees who catches, or says that
// it can't tell.
func TestThrowingThread(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o, exe := filepath.Join(dir, "a.o"), filepath.Join(dir, "a")
	for _, args := range [][]string{{"cc", "-w", "-O1", "-c", "-o", o, "testdata/throws.c"}, {"c++", "-w", "-O2", "-o", exe, "testdata/throws.cpp", o}} {
		if b, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
	}
	b, err := exec.Command(exe).Output()
	if err != nil {
		t.Fatal(err)
	}
	var missed, unsure int
	if _, err := fmt.Sscan(string(b), &missed, &unsure); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	t.Logf("in 300,000 looks, it couldn't tell %d times", unsure)
	if missed > 0 || unsure > 30000 {
		t.Errorf("in 300,000 looks, it missed the function %d times, and couldn't tell %d times", missed, unsure)
	}
}
