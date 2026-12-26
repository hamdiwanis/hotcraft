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
	all, _ := filepath.Glob(filepath.Join(tmp, fmt.Sprintf("hotcraft-%d-*", a.cmd.Process.Pid)))
	if len(all) != 1 {
		t.Fatalf("hcc's folder: %v", all)
	}
	mark := filepath.Join(all[0], "mark") // hcc would make the folder again, but not this
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("unshare", "--pid", "--fork", "--mount-proc", bin, "doctor")
	cmd.Dir, cmd.Env = t.TempDir(), append(os.Environ(), "TMPDIR="+tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Error("the folder was deleted")
	}
	a.patched(a.edit("main.cpp", `"v1"`, `"v2"`), "label()")
}
