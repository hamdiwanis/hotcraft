package record

import (
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"time"
)

// Find returns the last recording of a build that made the program, or nothing.
func Find(exe string) string {
	own, err1 := os.UserCacheDir()
	exe, err2 := filepath.Abs(exe)
	if err1 != nil || err2 != nil {
		return ""
	}
	return find(real(exe), own, caller())
}

func find(exe, own, other string) string {
	from, at, last := "", "", time.Time{}
	for _, cache := range []string{own, other} {
		found, _ := filepath.Glob(filepath.Join(cache, "hotcraft", "builds", "*", fileName))
		for _, path := range found {
			all, err1 := read(path)
			fi, err2 := os.Stat(path)
			if err1 == nil && err2 == nil && all[exe] != nil && fi.ModTime().After(last) {
				from, at, last = cache, path, fi.ModTime()
			}
		}
	}
	if from == own || from == "" {
		return at
	}
	// The other user must be able to go on with theirs.
	b, err := os.ReadFile(at)
	rel, _ := filepath.Rel(from, at)
	at = filepath.Join(own, rel)
	if err != nil || os.MkdirAll(filepath.Dir(at), 0o700) != nil || os.WriteFile(at, b, 0o600) != nil {
		return ""
	}
	return at
}

// caller returns the cache of the user who called sudo.
func caller() string {
	u, err := user.Lookup(os.Getenv("SUDO_USER"))
	if err != nil || os.Geteuid() != 0 {
		return ""
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(u.HomeDir, "Library", "Caches")
	}
	return filepath.Join(u.HomeDir, ".cache")
}
