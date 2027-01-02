package agent

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

const stores = `
#include <stdint.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
#define ROOM (3 << 20)
char target[64];
char **library = &optarg;
uintptr_t base;
int main(void) {
	const long offsets[] = {OFFSETS};
	char *p = mmap(0, ROOM + 2 * 65536, PROT_NONE, MAP_PRIVATE | MAP_ANON, -1, 0);
	p += 65536;
	mprotect(p, ROOM, PROT_READ | PROT_WRITE);
	for (unsigned i = 0; i < sizeof offsets / sizeof *offsets; i++) {
		uintptr_t v = (uintptr_t)target + i | (uintptr_t)i << 60;
		memcpy(p + offsets[i], &v, sizeof v);
	}
	*library = target + 63;
	__atomic_store_n(&base, (uintptr_t)p, __ATOMIC_SEQ_CST);
	sleep(1000);
}
`

var underscore = map[bool]string{true: "_"}[runtime.GOOS == "darwin"] // before the name of each symbol

// begun waits until the program has stored an address at at.
func begun(t *testing.T, c *Conn, at uint64) uint64 {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		b, err := c.Read(at, 8)
		if err != nil || time.Now().After(end) {
			t.Fatalf("the program doesn't begin: %v", err)
		}
		if v := le.Uint64(b); v != 0 {
			return v
		}
	}
}

// Pointers can be at any address, also where one of the pieces ends that the
// agent copies, and at the end of the memory.
func TestPointersAnywhere(t *testing.T) {
	offsets := []uint64{0, 9, 1<<20 - 7, 1<<20 + 1, 2<<20 - 11, 2<<20 + 64, 3<<20 - 16, 3<<20 - 8}
	c, exe, _ := start(t, door(t), strings.Replace(stores, "OFFSETS", strings.Trim(strings.ReplaceAll(fmt.Sprint(offsets), " ", ", "), "[]"), 1), nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) uint64 { return im.Globals[underscore+name].Addr + c.Slide }
	base, target := begun(t, c, at("base")), at("target")
	got, err := c.Pointers([][2]uint64{{target, target + 64}, {base + 512, base + 513}})
	if err != nil {
		t.Fatal(err)
	}
	for i, off := range offsets {
		if want := [2]uint64{base + off, target + uint64(i)}; !slices.Contains(got, want) {
			t.Errorf("the one at %#x isn't there: want %#x, got %#x", off, want, got)
		}
	}
	library, err := c.Read(at("library"), 8)
	if err != nil {
		t.Fatal(err)
	}
	if want := [2]uint64{le.Uint64(library), target + 63}; !slices.Contains(got, want) {
		t.Errorf("the one in a library isn't there: want %#x, got %#x", want, got)
	}
	for i := range got {
		for j := range got[:i] {
			if got[i] == got[j] {
				t.Errorf("%#x is there twice", got[i])
			}
		}
	}
}

// One can be across the end of the pages that the agent asks about together.
func TestPointersFull(t *testing.T) {
	c, exe, _ := start(t, door(t), `#include <string.h>
#include <sys/mman.h>
#include <unistd.h>
char target[64], *volatile base, *v = target;
int main(void) {
	char *m = mmap(0, 80 << 20, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0);
	memset(m, 1, 80 << 20);
	memcpy(m + (16 << 20) - 3, &v, 8);
	memcpy(m + (64 << 20) - 3, &v, 8);
	for (base = m;;) usleep(1000);
}
`, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	base := begun(t, c, im.Globals[underscore+"base"].Addr+c.Slide)
	target := im.Globals[underscore+"target"].Addr + c.Slide
	got, err := c.Pointers([][2]uint64{{target, target + 64}})
	for _, at := range []uint64{base + 16<<20 - 3, base + 64<<20 - 3} {
		if want := [2]uint64{at, target}; err != nil || !slices.Contains(got, want) {
			t.Errorf("want %#x, got %#x: %v", want, got, err)
		}
	}
}

// Hundreds of megabytes of the system's libraries can be written to, and by
// chance, something there looks like a pointer to the program.
func TestPointersUnwritten(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS loads its libraries together")
	}
	c, _, _ := start(t, door(t), strings.Replace(stores, "OFFSETS", "0", 1), nil)
	got, err := c.Pointers([][2]uint64{{1 << 32, 1<<32 + 1<<28}})
	if err != nil || len(got) > 2000 {
		t.Errorf("%d places look like pointers to a program: %v", len(got), err)
	}
}

// Two small numbers next to each other look like a pointer into a program that macOS
// loads at that address: the disk's number in realpath, and counts of malloc.
func TestPointersEarlier(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("programs on Linux are at larger addresses")
	}
	var root syscall.Stat_t
	if err := syscall.Stat("/", &root); err != nil {
		t.Fatal(err)
	}
	disk := 1<<32 | uint64(uint32(root.Dev))
	c, exe, _ := start(t, door(t), `#include <stdlib.h>
#include <unistd.h>
char target[64], *base;
int main(void) {
	realpath("/", malloc(1024));
	optarg = target;
	base = target;
	for (;;) usleep(1000);
}
`, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	target := begun(t, c, im.Globals[underscore+"base"].Addr+c.Slide)
	got, err := c.Pointers([][2]uint64{{disk, disk + 1}, {1<<32 + 1<<16 + 1, 1<<32 + 1<<16 + 256}})
	if err != nil || len(got) > 0 {
		t.Errorf("no code of the program stored these: %#x: %v", got, err)
	}
	if got, err := c.Pointers([][2]uint64{{target, target + 64}}); err != nil || len(got) != 2 {
		t.Errorf("want optarg and base, got %#x: %v", got, err)
	}
}

// A program that is loaded at a low address is where malloc's counters seem to point to.
func TestPointersOfMalloc(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS tells which memory is malloc's own")
	}
	c, exe, _ := start(t, door(t), `#include <mach/vm_statistics.h>
#include <stdint.h>
#include <sys/mman.h>
#include <unistd.h>
char target[64];
uintptr_t *volatile base;
int main(void) {
	uintptr_t *m = mmap(0, 4096, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, VM_MAKE_TAG(VM_MEMORY_MALLOC), 0);
	m[2] = (uintptr_t)target | 1ul << 56;
	m[4] = (uintptr_t)target;
	for (base = m;;) usleep(1000);
}
`, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	base := begun(t, c, im.Globals["_base"].Addr+c.Slide)
	target := im.Globals["_target"].Addr + c.Slide
	got, err := c.Pointers([][2]uint64{{target, target + 64}})
	if err != nil || slices.Contains(got, [2]uint64{base + 16, target}) || !slices.Contains(got, [2]uint64{base + 32, target}) {
		t.Errorf("want only the one at %#x, got %#x: %v", base+32, got, err)
	}
}

// Reading all of it would take minutes.
func TestPointersReserved(t *testing.T) {
	size := "1ul << 43"
	if runtime.GOOS == "linux" { // it leaves larger ones out
		size = "1ul << 39"
	}
	c, exe, _ := start(t, door(t), strings.Replace(`#include <sys/mman.h>
#include <unistd.h>
char target[64], **volatile base;
int main(void) {
	char **m = mmap(0, SIZE, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
	if (m == MAP_FAILED) return 1;
	m[1 << 20] = target;
	for (base = m;;) usleep(1000);
}
`, "SIZE", size, 1), nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	base := begun(t, c, im.Globals[underscore+"base"].Addr+c.Slide)
	target := im.Globals[underscore+"target"].Addr + c.Slide
	got, err := c.Pointers([][2]uint64{{target, target + 64}})
	if want := [2]uint64{base + 8<<20, target}; err != nil || !slices.Contains(got, want) {
		t.Errorf("want %#x, got %#x: %v", want, got, err)
	}
}
