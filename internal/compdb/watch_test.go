package compdb

import (
	"os"
	"path/filepath"
	"testing"
)

func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestOthers(t *testing.T) {
	dir := folder(t, map[string]string{"compile_commands.json": `[{"directory": "/p", "file": "a.c", "command": "cc -c a.c"}, {"directory": "/p", "file": "low.S", "command": "cc -c low.S -o low.o"}]`})
	es, err := Load(dir)
	if err != nil || len(es) != 1 || es[0].Source != "/p/a.c" {
		t.Fatal(es, err)
	}
	other, err := Others(dir)
	if err != nil || len(other) != 1 || other[0].Source != "/p/low.S" {
		t.Error(other, err)
	}
}
