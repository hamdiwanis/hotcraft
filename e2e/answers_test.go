package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const slowly = `#!/bin/sh
echo 'hcc ✓ patched one() · 1ms' >&2
sleep 0.01
echo 'hcc · app on disk is still the old build' >&2
until grep -q two main.c; do sleep 0.01; done
echo 'hcc ✓ patched two() · 1ms' >&2
`

// What hotcraft still says about one save is no answer to the next.
func TestAnswers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a := &app{t: t, dir: dir, cwd: dir, bin: filepath.Join(dir, "hotcraft"), done: make(chan error, 1)}
	for name, text := range map[string]string{"hotcraft": slowly, "main.c": "one"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a.begin("off")
	a.waitLog("patched one()")
	a.patched(a.edit("main.c", "one", "two"), "two()")
}

// A stopped hotcraft doesn't collect a compiler that has ended.
func TestCompiling(t *testing.T) {
	parent := exec.Command("sh", "-c", `sh -c "sleep 2; :" & exec sleep 60`)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { parent.Process.Kill(); parent.Wait() })
	a := &app{t: t, cmd: parent}
	if !a.compiling() {
		t.Error("a compiler at work doesn't count")
	}
	for end := time.Now().Add(time.Minute); a.compiling(); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("a compiler that has ended still counts")
		}
	}
}
