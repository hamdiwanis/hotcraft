package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// tempDir returns a folder for a test. What still runs there at the end of the
// test is killed.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		said := false
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			left := running(dir)
			if len(left) == 0 {
				return
			} else if !said {
				t.Logf("still running at the end: %v", left)
				said = true
			}
			for pid := range left {
				syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		t.Errorf("can't end %v", running(dir))
	})
	return dir
}

// running returns the processes that have to do with a folder, and their commands.
func running(dir string) map[int]string {
	out := map[int]string{}
	if runtime.GOOS != "linux" {
		b, _ := exec.Command("lsof", "-t", "+D", dir).Output()
		for _, f := range strings.Fields(string(b)) {
			if pid, _ := strconv.Atoi(f); pid > 1 && pid != os.Getpid() {
				out[pid] = f
			}
		}
		return out
	}
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		pid, _ := strconv.Atoi(filepath.Base(p))
		if pid == os.Getpid() {
			continue
		}
		exe, _ := os.Readlink(p + "/exe")
		cwd, _ := os.Readlink(p + "/cwd")
		args, _ := os.ReadFile(p + "/cmdline")
		if strings.HasPrefix(exe, dir+"/") || strings.HasPrefix(cwd+"/", dir+"/") || strings.Contains(string(args), dir) {
			out[pid] = strings.TrimSpace(strings.ReplaceAll(string(args), "\x00", " "))
		}
	}
	return out
}

func TestTempDirEnds(t *testing.T) {
	t.Parallel()
	var left []*exec.Cmd
	t.Run("leave", func(t *testing.T) {
		dir := tempDir(t)
		for _, args := range [][]string{{"sleep", "1000"}, {"sh", "-c", "trap '' TERM HUP; while :; do sleep 0.1; done"}} {
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Dir = dir
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			left = append(left, cmd)
		}
	})
	for _, cmd := range left {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(wait()):
			cmd.Process.Kill()
			t.Errorf("%v outlives its test", cmd.Args)
		}
	}
}
