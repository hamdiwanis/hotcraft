package partial

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Somebody else builds in the folder, and doesn't come to an end.
func TestStopWaiting(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(t.TempDir(), "make")
	cc := exec.Command("cc", "-x", "c", "-", "-o", name)
	cc.Stdin = strings.NewReader("#include <unistd.h>\nint main() { sleep(1000); }")
	if b, err := cc.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	cmd := exec.Command(name)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	for end := time.Now().Add(10 * time.Second); !busy(dir); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the build of somebody else isn't seen")
		}
	}

	stop := errors.New("stop")
	for name, p := range map[string]func(ctx context.Context, say func(string)) project{
		"ninja": func(ctx context.Context, say func(string)) project {
			return &ninja{ctx: ctx, dir: dir, tool: "false", say: say}
		},
		"make": func(ctx context.Context, say func(string)) project {
			return &makefiles{ctx: ctx, dir: dir, tool: "false", say: say}
		},
	} {
		ctx, cancel := context.WithCancelCause(context.Background())
		begun := time.Now()
		p := p(ctx, func(string) { time.AfterFunc(100*time.Millisecond, func() { cancel(stop) }) })
		if err := p.refresh(); !errors.Is(err, stop) {
			t.Errorf("%s: got %v, want %v", name, err, stop)
		}
		if d := time.Since(begun); d < 100*time.Millisecond || d > 3*time.Second {
			t.Errorf("%s: it took %v", name, d)
		}
	}
}
