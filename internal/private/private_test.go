package private

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("PRIVATE_TEST_HOLD") != "" {
		fmt.Println(Temporary())
		select {}
	}
	if os.Getenv("PRIVATE_TEST_CLEAN") != "" {
		Clean(func(string) {})
		return
	}
	os.Exit(m.Run())
}

// temp is a short folder for temporary files, for the sockets in it.
func temp(t *testing.T) string {
	dir, err := os.MkdirTemp("", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("TMPDIR", dir)
	return dir
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

func TestClean(t *testing.T) {
	dir := temp(t)
	const gone = 999999999
	want := map[string]bool{}
	add := func(name string, pid int, stays bool, prepare func(dir string)) {
		d := filepath.Join(dir, fmt.Sprintf("hotcraft-%d-%d", pid, len(want)+1))
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(name, err)
		}
		os.WriteFile(filepath.Join(d, "a"), nil, 0o600)
		prepare(d)
		want[d] = stays
		t.Log(filepath.Base(d), name)
	}
	nothing := func(string) {}
	add("runs in another container", gone, true, func(d string) {
		f, err := hold(d)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
	})
	add("killed", gone, false, nothing)
	add("killed, and had this process's pid", os.Getpid(), false, nothing)
	add("too old to lock its folder", os.Getppid(), true, nothing)
	add("open to others", gone, true, func(d string) { os.Chmod(d, 0o755) })
	if os.Geteuid() == 0 {
		add("another user's", gone, true, func(d string) { os.Chown(d, 65534, -1) })
	}
	var dropped []string
	Clean(func(d string) { dropped = append(dropped, d) })
	for d, stays := range want {
		if exists(d) != stays || slices.Contains(dropped, d) == stays {
			t.Errorf("%s: there is %v, dropped %v", filepath.Base(d), exists(d), slices.Contains(dropped, d))
		}
	}
}

func TestTempDir(t *testing.T) {
	dir := temp(t)
	for mode, want := range map[os.FileMode]string{0o700: dir, 0o777: "/tmp", 0o777 | os.ModeSticky: dir} {
		if os.Chmod(dir, mode); TempDir() != want {
			t.Errorf("mode %v: %s", mode, TempDir())
		}
	}
	if os.Geteuid() == 0 {
		if os.Chown(dir, 65534, -1); TempDir() != "/tmp" {
			t.Errorf("another user's: %s", TempDir())
		}
	}
	if os.RemoveAll(dir); TempDir() != dir {
		t.Errorf("one that isn't there: %s", TempDir())
	}
}

func TestKilled(t *testing.T) {
	temp(t)
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "PRIVATE_TEST_HOLD=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	dir, _, _ := strings.Cut(line, " ")
	Clean(func(string) {})
	if !exists(dir) {
		t.Errorf("%q of a running hcc is gone", dir)
	}
	cmd.Process.Kill()
	cmd.Wait()
	Clean(func(string) {})
	if exists(dir) {
		t.Errorf("%q of a killed hcc is still there", dir)
	}
}

func TestTemporaryDuringClean(t *testing.T) {
	temp(t)
	done := make(chan bool)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					Clean(func(string) {})
				}
			}
		}()
	}
	for range 300 {
		dir, err := Temporary()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if Remove(dir); exists(dir) || slices.Contains(Held(), dir) {
			t.Fatal("still there")
		}
	}
	close(done)
	wg.Wait()
}

func TestCache(t *testing.T) {
	base, me := t.TempDir(), os.Geteuid()
	roots := func() (string, error) { t.Error("not for this user"); return "", nil }
	dir, err := cache(base, me, roots)
	if fi, err2 := os.Stat(dir); err != nil || err2 != nil || fi.Mode().Perm() != 0o700 || dir != filepath.Join(base, "hotcraft") {
		t.Fatal(dir, err, err2)
	}
	if _, err := cache(base, me+1, roots); err == nil || !strings.Contains(err.Error(), "belongs to ") {
		t.Errorf("another user's: %v", err)
	}
	os.Chmod(dir, 0o770)
	if _, err := cache(base, me, roots); err == nil || !strings.Contains(err.Error(), "others can change") {
		t.Errorf("one that a group can change: %v", err)
	}
}

func TestCacheOfRoot(t *testing.T) {
	home, own := filepath.Join(t.TempDir(), "home"), t.TempDir()
	os.Mkdir(home, 0o700)
	if os.Geteuid() == 0 {
		if err := os.Chown(home, 65534, -1); err != nil {
			t.Skip(err)
		}
	}
	base := filepath.Join(home, ".cache")
	dir, _ := cache(base, 0, func() (string, error) { return own, nil })
	if exists(base) || os.Geteuid() == 0 && dir != filepath.Join(own, "hotcraft") {
		t.Errorf("%q, and the user's own folder is there: %v", dir, exists(base))
	}
	if os.Geteuid() == 0 {
		dir, err := cache(own, 0, func() (string, error) { return "", syscall.EINVAL })
		if err != nil || dir != filepath.Join(own, "hotcraft") {
			t.Errorf("root's own: %q %v", dir, err)
		}
	}
}

func TestRestore(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	dir, err := Temporary()
	if err != nil {
		t.Fatal(err)
	}
	defer Remove(dir)
	was := held[dir]
	if err := Restore(dir); err != nil || held[dir] != was {
		t.Errorf("it was there: %v", err)
	}
	os.RemoveAll(dir)
	if err := Restore(dir); err != nil || !Only(dir) {
		t.Errorf("it was gone: %v", err)
	}
	if Clean(func(string) {}); !exists(dir) {
		t.Error("the new one isn't locked")
	}
	os.RemoveAll(dir)
	os.MkdirAll(filepath.Join(dir, "p"), 0o750)
	if err := Restore(dir); err != nil || !Only(dir) || exists(filepath.Join(dir, "p")) {
		t.Errorf("a compiler has made it: %v", err)
	}
	os.RemoveAll(os.TempDir())
	if err := Restore(dir); err == nil {
		t.Error("there is no folder for temporary files")
	}
}

func TestRemoveOnSlowDisk(t *testing.T) {
	defer func(was time.Duration) { patience = was }(patience)
	patience = 0
	dir, err := Temporary()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3000 {
		if err := os.Symlink("x", filepath.Join(dir, strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	Remove(dir)
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("it waited: %v", err)
	}
	for end := time.Now().Add(time.Minute); slices.Contains(Held(), dir); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it still holds the folder")
		}
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}
