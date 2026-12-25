package partial

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Somebody else builds in the folder, and doesn't come to an end.
func TestStopWaiting(t *testing.T) {
	dir := t.TempDir()
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), "make")
	if err := os.WriteFile(name, b, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(name, "1000")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	for end := time.Now().Add(10 * time.Second); !busy(dir); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Skip("a copy of sleep doesn't pass for make here")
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
