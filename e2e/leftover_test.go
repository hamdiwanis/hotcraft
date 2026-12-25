package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The README says what to delete to be rid of hotcraft.
func TestLeavesOnly(t *testing.T) {
	t.Parallel()
	a := project(t, "make")
	home := t.TempDir()
	tmp, err := os.MkdirTemp("", "hc") // short, for the sockets in it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	a.env = []string{"HOME=" + home, "TMPDIR=" + tmp, "XDG_CACHE_HOME="}
	a.running("make")
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
	a.end()
	a.in("doctor", "-build", "make", "--", "./app")
	a.in("report", "-build", "make", "--", "./app")
	if !strings.Contains(a.text("hcc-report.txt"), "watching") {
		t.Errorf("a report without messages: %s", a.text("hcc-report.txt"))
	}

	cache := filepath.Join(home, ".cache", "hotcraft")
	if runtime.GOOS == "darwin" {
		cache = filepath.Join(home, "Library", "Caches", "hotcraft")
	}
	if _, err := os.Stat(cache); err != nil {
		t.Error(err)
	}
	filepath.WalkDir(home, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(path, cache+"/") {
			t.Errorf("left behind: %s", path)
		}
		return nil
	})
	if left, _ := filepath.Glob(filepath.Join(tmp, "h*")); len(left) > 0 {
		t.Errorf("left behind: %s", left)
	}
}
