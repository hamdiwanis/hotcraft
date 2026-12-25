package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoCompiler(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("PATH", dir)
	for cc, want := range map[string]string{"": `no C compiler "cc"`, "gcc-99": `no C compiler "gcc-99"`, dir + "/gcc": `no C compiler "` + dir + `/gcc"`} {
		t.Setenv("CC", cc)
		_, err := Library()
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "install gcc or clang") {
			t.Errorf("CC=%s: %v", cc, err)
		}
	}
	t.Setenv("CC", filepath.Join(dir, "broken"))
	if err := os.WriteFile(filepath.Join(dir, "broken"), []byte("#!/bin/sh\necho no headers; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Library(); err == nil || !strings.Contains(err.Error(), "no headers") {
		t.Error(err)
	}
}
