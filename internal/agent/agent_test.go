package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestNoCompiler(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("PATH", dir)
	for cc, want := range map[string]string{"": `no C compiler "cc"`, "gcc-99": `no C compiler "gcc-99"`, dir + "/gcc": `no C compiler "` + dir + `/gcc"`} {
		t.Setenv("CC", cc)
		_, err := Library(context.Background())
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "install gcc or clang") {
			t.Errorf("CC=%s: %v", cc, err)
		}
	}
	t.Setenv("CC", "ccache-99 gcc")
	if _, err := Library(t.Context()); err == nil || !strings.Contains(err.Error(), `no C compiler "ccache-99 gcc"`) {
		t.Error(err)
	}
	t.Setenv("CC", filepath.Join(dir, "broken"))
	if err := os.WriteFile(filepath.Join(dir, "broken"), []byte("#!/bin/sh\necho no headers; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Library(context.Background()); err == nil || !strings.Contains(err.Error(), "no headers") {
		t.Error(err)
	}
}

func TestStacks(t *testing.T) {
	var b []byte
	for _, v := range []uint64{7, 120, 2, 0x100, 0x200, 8, 0, 1, 0x300} {
		b = le.AppendUint64(b, v)
	}
	got, err := stacks(b)
	want := []pause.Stack{{Thread: 7, Ran: 120, At: []uint64{0x100, 0x200}}, {Thread: 8, At: []uint64{0x300}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	for _, n := range []int{8, 32, len(b) - 8} {
		if got, err := stacks(b[:n]); err == nil {
			t.Errorf("%d bytes: %v", n, got)
		}
	}
}

func TestCompilerOfWords(t *testing.T) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	real, err := exec.LookPath(cc)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "my tools")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "cc")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	for _, cc := range []string{"env A=1 " + cc, filepath.Join(dir, "cc")} {
		t.Setenv("CC", cc)
		lib, err := Library(t.Context())
		if err != nil {
			t.Fatalf("CC=%s: %v", cc, err)
		}
		tmp := t.TempDir()
		path, err := Preload(lib, tmp)
		if runtime.GOOS == "darwin" {
			tmp = filepath.Dir(lib)
		}
		if err != nil || filepath.Dir(path) != tmp {
			t.Errorf("%s, %v", path, err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
		if _, err := Preload(lib+":", dir); err == nil {
			t.Error("a colon in both paths is fine?")
		}
	}
}
