package agent

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

const occupies = `
#include <sys/mman.h>
#include <unistd.h>
void *volatile want;
int main(void) {
	for (;; usleep(1000)) {
		if (!want) continue;
		*(char *)mmap(want, 1 << 16, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_FIXED, -1, 0) = 7;
		want = 0;
	}
}
`

// Until something is written there, the memory for new code is the program's to
// take, and doesn't count for its limits.
func TestPoolWhenNeeded(t *testing.T) {
	c, exe, _ := start(t, door(t), occupies, nil)
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := c.Images(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", c.PID))
	var pages uint64
	if fmt.Sscan(string(b), &pages); err != nil || pages*c.Page > 40<<20 {
		t.Errorf("the program has %d MB, %v", pages*c.Page>>20, err)
	}

	const part = 1 << 16
	want, theirs := im.Globals["want"].Addr+c.Slide, c.FirstPool+part
	if err := c.Write(want, le.AppendUint64(nil, theirs), false); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if b, err := c.Read(want, 8); err != nil || time.Now().After(end) {
			t.Fatal("the program doesn't take it", err)
		} else if le.Uint64(b) == 0 {
			break
		}
	}
	code := make([]byte, part+1)
	if err := c.Write(c.FirstPool, code, true); !errors.Is(err, ErrTaken) {
		t.Errorf("memory of the program: %v", err)
	}
	if b, err := c.Read(theirs, 1); err != nil || b[0] != 7 {
		t.Errorf("the program finds %v there, %v", b, err)
	}
	if err := errors.Join(c.Write(c.FirstPool, code[:part], true), c.Write(theirs+part, code, true)); err != nil {
		t.Error(err)
	}
}
