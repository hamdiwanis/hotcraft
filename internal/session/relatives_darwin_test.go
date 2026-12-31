package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ps cuts its lines if it doesn't write to a terminal.
func TestLookLongPath(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, strings.Repeat("long", 40), "a folder")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte("#include <unistd.h>\nint main(void) { return sleep(60); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cc", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd := exec.Command(exe)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	if got := look().exe(cmd.Process.Pid); got != exe {
		t.Errorf("got %q, want %q", got, exe)
	}
}
