package agent

import (
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

const holes = `
#include <sys/mman.h>
#include <unistd.h>
__attribute__((aligned(65536))) char space[4 * 65536] = {1};
int main(void) {
	space[2 * 65536] = 3;
	if (mprotect(space + 65536, 65536, PROT_NONE) || munmap(space + 3 * 65536, 65536)) return 1;
	write(1, "", 1);
	sleep(60);
}
`

// The connection stays when hotcraft asks for memory that isn't there.
func TestReadHoles(t *testing.T) {
	c, exe, _ := start(t, door(t), holes, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	k := im.Globals["space"]
	if runtime.GOOS == "darwin" {
		k = im.Globals["_space"]
	}
	const part = 65536
	at := k.Addr + c.Slide
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err = c.Read(at+3*part, 1); err != nil || time.Now().After(end) {
			break
		}
	}
	for range 2 {
		for _, r := range [][2]uint64{{0, 4 * part}, {2*part + 8, 2 * part}, {3 * part, 1}, {3*part - 4, 8}} {
			if b, err := c.Read(at+r[0], r[1]); !errors.Is(err, ErrRefused) {
				t.Errorf("%d bytes at %d: got %d, %v", r[1], r[0], len(b), err)
			}
		}
		if b, err := c.Read(at+2*part, part); err != nil || len(b) != part || b[0] != 3 {
			t.Errorf("what is there: %d bytes, %v", len(b), err)
		}
		if b, err := c.Read(at, 3*part); runtime.GOOS == "linux" && (err != nil || b[2*part] != 3) {
			t.Errorf("with a locked part: %d bytes, %v", len(b), err)
		}
	}
}
