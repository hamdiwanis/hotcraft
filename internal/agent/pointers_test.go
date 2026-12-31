package agent

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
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

// Pointers can be at any address, also where one of the pieces ends that the
// agent copies, and at the end of the memory.
func TestPointersAnywhere(t *testing.T) {
	offsets := []uint64{0, 9, 1<<20 - 7, 1<<20 + 1, 2<<20 - 11, 2<<20 + 64, 3<<20 - 16, 3<<20 - 8}
	c, exe, _ := start(t, door(t), strings.Replace(stores, "OFFSETS", strings.Trim(strings.ReplaceAll(fmt.Sprint(offsets), " ", ", "), "[]"), 1), nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) uint64 {
		if runtime.GOOS == "darwin" {
			name = "_" + name
		}
		return im.Globals[name].Addr + c.Slide
	}
	var base uint64
	for end := time.Now().Add(20 * time.Second); base == 0; time.Sleep(time.Millisecond) {
		b, err := c.Read(at("base"), 8)
		if err != nil || time.Now().After(end) {
			t.Fatalf("the program doesn't begin: %v", err)
		}
		base = le.Uint64(b)
	}
	target := at("target")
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

func TestPointersReserved(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Linux leaves large reservations out")
	}
	c, exe, _ := start(t, door(t), `#include <sys/mman.h>
#include <unistd.h>
char target[64], **volatile base;
int main(void) {
	char **m = mmap(0, 1ul << 43, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_NORESERVE, -1, 0);
	if (m == MAP_FAILED) return 1;
	m[1 << 20] = target;
	for (base = m;;) usleep(1000);
}
`, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	var base uint64
	for end := time.Now().Add(20 * time.Second); base == 0; time.Sleep(time.Millisecond) {
		b, err := c.Read(im.Globals["_base"].Addr+c.Slide, 8)
		if err != nil || time.Now().After(end) {
			t.Fatalf("the program doesn't begin: %v", err)
		}
		base = le.Uint64(b)
	}
	target := im.Globals["_target"].Addr + c.Slide
	got, err := c.Pointers([][2]uint64{{target, target + 64}})
	if want := [2]uint64{base + 8<<20, target}; err != nil || !slices.Contains(got, want) {
		t.Errorf("want %#x, got %#x: %v", want, got, err)
	}
}
