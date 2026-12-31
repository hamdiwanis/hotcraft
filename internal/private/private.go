// Package private has the folders that only hcc's user can open: the temporary
// ones, and the cache.
package private

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

var (
	mu   sync.Mutex
	held = map[string]*os.File{} // the locks of this process, by folder
)

// Temporary makes a folder that lasts until Remove. Its lock shows that hcc
// still runs, also to one in another container that shares the folder for
// temporary files but not the pids. The system drops it when hcc is killed, and
// systemd deletes no old files from a locked folder.
func Temporary() (string, error) {
	for {
		dir, err := os.MkdirTemp(TempDir(), fmt.Sprintf("hotcraft-%d-", os.Getpid()))
		if err != nil {
			return "", err
		}
		lock, err := hold(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue // another hcc took it for one that was left behind
		} else if err != nil {
			os.RemoveAll(dir)
			return "", err
		}
		mu.Lock()
		held[dir] = lock
		mu.Unlock()
		return dir, nil
	}
}

// TempDir is os.TempDir, unless somebody else could put a folder of their own in
// the place of hcc's there, as when sudo keeps TMPDIR.
func TempDir() string {
	dir := os.TempDir()
	fi, err := os.Stat(dir)
	if err == nil && (Owner(fi) != 0 && Owner(fi) != os.Geteuid() || fi.Mode()&0o002 != 0 && fi.Mode()&os.ModeSticky == 0) {
		return "/tmp"
	}
	return dir
}

func hold(dir string) (*os.File, error) {
	f, err := open(dir)
	if err != nil {
		return nil, err
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_EX) // where that isn't possible, nobody else can do it either
	if !is(f, dir) {
		f.Close()
		return nil, fs.ErrNotExist
	}
	return f, nil
}

func open(dir string) (*os.File, error) {
	return os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
}

// is reports whether an open folder still has its path.
func is(f *os.File, dir string) bool {
	one, err1 := f.Stat()
	other, err2 := os.Lstat(dir)
	return err1 == nil && err2 == nil && os.SameFile(one, other)
}

// Restore makes a folder of Temporary again if it was deleted.
func Restore(dir string) error {
	mu.Lock()
	defer mu.Unlock()
	was := held[dir]
	if was == nil || is(was, dir) {
		return nil
	}
	if fi, err := os.Lstat(dir); err == nil && fi.IsDir() && Owner(fi) == os.Geteuid() {
		os.RemoveAll(dir) // clang makes the folder of what it writes
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	lock, err := hold(dir)
	if err != nil {
		return err
	}
	was.Close()
	held[dir] = lock
	return nil
}

// patience is how long Remove waits for the disk.
var patience = 20 * time.Second

// Remove deletes a folder that Temporary made. If that takes long, it goes on
// meanwhile, and Clean deletes what is left if this process ends before.
func Remove(dir string) {
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		os.RemoveAll(dir)
		mu.Lock()
		defer mu.Unlock()
		if f := held[dir]; f != nil {
			f.Close()
			delete(held, dir)
		}
	}()
	select {
	case <-gone:
	case <-time.After(patience):
	}
}

// Held lists the folders that this process has.
func Held() (dirs []string) {
	mu.Lock()
	defer mu.Unlock()
	for d := range held {
		dirs = append(dirs, d)
	}
	return dirs
}

// Clean deletes what this user's killed hccs have left, after a call of drop.
func Clean(drop func(dir string)) {
	dirs, _ := filepath.Glob(filepath.Join(TempDir(), "hotcraft-*-*"))
	for _, d := range dirs {
		var pid, n int
		if _, err := fmt.Sscanf(filepath.Base(d), "hotcraft-%d-%d", &pid, &n); err != nil || !Only(d) {
			continue
		}
		if pid != os.Getpid() && syscall.Kill(pid, 0) != syscall.ESRCH { // it may be too old to lock its folders
			continue
		}
		f, err := open(d)
		if err != nil {
			continue
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil && is(f, d) {
			drop(d)
			os.RemoveAll(d)
		}
		f.Close()
	}
}

// Only reports whether only this user can have put something in a folder.
func Only(dir string) bool {
	fi, err := os.Lstat(dir)
	return err == nil && fi.IsDir() && fi.Mode().Perm()&0o077 == 0 && Owner(fi) == os.Geteuid()
}

// Owner returns the user that a file belongs to.
func Owner(fi os.FileInfo) int { return int(fi.Sys().(*syscall.Stat_t).Uid) }

// Cache returns the folder for what hcc keeps, and makes it if needed. hcc
// loads libraries from there, so nobody else may be able to change it.
func Cache() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return cache(base, os.Geteuid(), rootsOwn)
}

func rootsOwn() (string, error) {
	root, err := user.LookupId("0")
	if err != nil {
		return "", err
	}
	return UserCache(root), nil
}

// UserCache is os.UserCacheDir for another user.
func UserCache(u *user.User) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(u.HomeDir, "Library", "Caches")
	}
	return filepath.Join(u.HomeDir, ".cache")
}

func cache(base string, uid int, roots func() (string, error)) (string, error) {
	if uid == 0 && !belongs(base, 0) { // sudo may keep HOME, and what root makes there locks its owner out
		var err error
		if base, err = roots(); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(base, "hotcraft")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		if runtime.GOOS == "linux" {
			err = fmt.Errorf("%w. Name another folder for hcc's cache in XDG_CACHE_HOME", err)
		}
		return "", err
	}
	fi, err := os.Stat(dir)
	switch {
	case err != nil:
		return "", err
	case Owner(fi) != uid:
		name := fmt.Sprint("the user ", Owner(fi))
		if u, err := user.LookupId(fmt.Sprint(Owner(fi))); err == nil {
			name = u.Username
		}
		return "", fmt.Errorf("hcc's cache %s belongs to %s, and hcc loads libraries from there. Delete it, and hcc makes a new one", dir, name)
	case fi.Mode().Perm()&0o022 != 0:
		return "", fmt.Errorf("others can change hcc's cache %s, and hcc loads libraries from there. Delete it, and hcc makes a new one", dir)
	}
	return dir, nil
}

// belongs reports whether a folder is a user's, or the first one above it that
// exists.
func belongs(dir string, uid int) bool {
	for {
		fi, err := os.Stat(dir)
		if err == nil {
			return Owner(fi) == uid
		}
		if dir == filepath.Dir(dir) {
			return false
		}
		dir = filepath.Dir(dir)
	}
}
