package agent

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

const readsWhole = `
#include <unistd.h>
struct { char c; short s; int i; long long l; int j; } volatile whole[200];
volatile int torn, rounds;
int main(void) {
	for (;; rounds++) {
		for (int k = 0; k < 200; k++) {
			short s = whole[k].s;
			int i = whole[k].i, j = whole[k].j;
			long long l = whole[k].l;
			if (s != (short)(0x0101 * (s & 255))) torn |= 1;
			if (i != 0x01010101 * (i & 255) || j != 0x01010101 * (j & 255)) torn |= 2;
			if (l != 0x0101010101010101 * (l & 255)) torn |= 4;
		}
	}
}
`

// A thread that reads while hotcraft writes never gets half of a number or a pointer.
func TestWritesWholeNumbers(t *testing.T) {
	c, exe, _ := start(t, door(t), readsWhole, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	where := func(name string) uint64 {
		if runtime.GOOS == "darwin" {
			name = "_" + name
		}
		k, ok := im.Globals[name]
		if !ok {
			t.Fatalf("no %s in the program", name)
		}
		return k.Addr + c.Slide
	}
	at := where("whole")
	for i := range 3000 {
		if err := c.Write(at, bytes.Repeat([]byte{byte(1 + i%2)}, 200*24-4), false); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"rounds", "torn"} {
		b, err := c.Read(where(n), 4)
		if err != nil {
			t.Fatal(err)
		} else if got := le.Uint32(b); (n == "torn") != (got == 0) {
			t.Errorf("%s is %d", n, got)
		}
	}
}
