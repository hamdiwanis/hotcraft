package agent

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWaitingThread(t *testing.T) {
	t.Parallel()
	exe := filepath.Join(t.TempDir(), "a")
	if b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-w", "-o", exe, "testdata/waits.c").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	b, err := exec.Command(exe).Output()
	if err != nil {
		t.Fatal(err)
	}
	var waits, naps, waitsInSystem, napsInSystem int
	if _, err := fmt.Sscan(string(b), &waits, &naps, &waitsInSystem, &napsInSystem); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	t.Logf("in 99 looks, the system time of the one that waits changed %d times, of the other one %d times", waitsInSystem, napsInSystem)
	if waits > 0 || naps < 90 {
		t.Errorf("in 99 looks, the one that waits was at work %d times, the other one %d times", waits, naps)
	}
}
