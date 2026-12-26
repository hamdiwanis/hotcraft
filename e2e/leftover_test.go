package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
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

// An hcc in a container that shares the folder for temporary files, but not the
// pids, leaves this one's folder alone.
func TestFolderOfAnotherContainer(t *testing.T) {
	t.Parallel()
	if out, err := exec.Command("unshare", "--pid", "--fork", "--mount-proc", "true").CombinedOutput(); err != nil {
		t.Skipf("%v %s", err, out)
	}
	a := project(t, "make")
	tmp := temporary(t)
	a.env = append(a.env, "TMPDIR="+tmp)
	a.running("make")
	folder := func() os.FileInfo {
		t.Helper()
		all, _ := filepath.Glob(filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-*", a.cmd.Process.Pid)))
		if len(all) != 1 {
			t.Fatalf("hcc's folder: %v", all)
		}
		fi, err := os.Stat(all[0])
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	was := folder()
	cmd := exec.Command("unshare", "--pid", "--fork", "--mount-proc", bin, "doctor")
	cmd.Dir, cmd.Env = t.TempDir(), append(os.Environ(), "TMPDIR="+tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !os.SameFile(was, folder()) {
		t.Error("it is another folder")
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
}
