package partial

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A source is saved in the second in which its object file was made.
func TestSavedInTheSameSecond(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const target = "CMakeFiles/a.dir"
	write("CMakeFiles/Makefile2", "")
	write(target+"/build.make", target+"/depend:\n"+target+"/a.c.o: a.h\n\tcp a.h $@\n")
	write("a.h", "new")
	write(target+"/a.c.o", "old")
	write("a", "")
	program := filepath.Join(dir, "a")
	write(target+"/a.c.o.d", target+"/a.c.o: a.h\n")
	second := time.Now().Truncate(time.Second).Add(-time.Minute)
	for name, at := range map[string]time.Duration{target + "/a.c.o": 100 * time.Millisecond, "a": 500 * time.Millisecond, "a.h": 900 * time.Millisecond} {
		if err := os.Chtimes(filepath.Join(dir, name), second.Add(at), second.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	tool, err := exec.LookPath("make")
	if err != nil {
		t.Skip(err)
	}
	m := &makefiles{ctx: context.Background(), dir: dir, tool: tool, say: func(string) {}, targets: []string{target}, target: map[string]string{program: target}}
	if err := m.build([]string{filepath.Join(dir, target, "a.c.o")}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(program)
	if err != nil {
		t.Fatal(err)
	}
	if older := fi.ModTime().Before(second); older != (runtime.GOOS == "darwin") { // only its make compares whole seconds
		t.Errorf("the program is from %v, and the save from %v", fi.ModTime(), second)
	}
	if b, err := os.ReadFile(filepath.Join(dir, target, "a.c.o")); err != nil || string(b) != "new" {
		t.Errorf("made from the old text: %q %v", b, err)
	}
}
