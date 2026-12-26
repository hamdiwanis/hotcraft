// Package trust says whose files hcc runs commands from. Somebody else could
// have put one where hcc looks, to have their commands run.
package trust

import (
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	"github.com/hamdiwanis/hotcraft/internal/private"
)

// Foreign is a file or folder that somebody else can change.
type Foreign struct {
	Path string
	UID  int // of its owner, or -1 if everybody can write to it
}

func (f *Foreign) Error() string {
	if f.UID < 0 {
		return "every user can write to " + f.Path
	}
	return f.Path + " belongs to " + f.Owner()
}

func (f *Foreign) Owner() string {
	id := strconv.Itoa(f.UID)
	if u, err := user.LookupId(id); err == nil {
		return u.Username
	}
	return "user " + id
}

// circle is who may change a file: root, the person, and who can change what
// the person has named.
type circle struct {
	uids     map[int]bool
	everyone bool
}

var (
	mu   sync.Mutex
	ours = start(os.Geteuid(), os.Getenv("SUDO_UID"))
)

// start has who called sudo, too: that user can be root anyway.
func start(me int, caller string) circle {
	c := circle{uids: map[int]bool{0: true, me: true}}
	if uid, err := strconv.Atoi(caller); err == nil && me == 0 {
		c.uids[uid] = true
	}
	return c
}

// Named is for what the person has named, or started hcc in: they trust who
// can change that.
func Named(path string) {
	mu.Lock()
	defer mu.Unlock()
	paths := []string{path}
	if fi, err := os.Stat(path); err == nil {
		ours.named(fi)
		if all, err := parts(path); err == nil && !fi.IsDir() {
			paths = all
		}
	}
	for _, p := range paths {
		if fi, err := os.Lstat(p); err == nil {
			ours.named(fi)
		}
	}
}

// parts are what somebody can change to have another file at a path.
func parts(path string) ([]string, error) {
	to, err := filepath.EvalSymlinks(path)
	return []string{path, filepath.Dir(path), filepath.Dir(to)}, err
}

func (c *circle) named(fi os.FileInfo) {
	c.uids[private.Owner(fi)] = true
	c.everyone = c.everyone || open(fi)
}

func (c *circle) check(path string, fi os.FileInfo) error {
	if uid := private.Owner(fi); !c.uids[uid] {
		return &Foreign{path, uid}
	}
	if open(fi) && !c.everyone {
		return &Foreign{path, -1}
	}
	return nil
}

// open reports whether every user can change it. In a folder such as /tmp, they
// can't replace each other's files.
func open(fi os.FileInfo) bool {
	return fi.Mode()&fs.ModeSymlink == 0 && fi.Mode()&0o002 != 0 && !(fi.IsDir() && fi.Mode()&fs.ModeSticky != 0)
}

// Read reads a file, and returns a *Foreign if somebody else can change it.
func Read(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) // not to wait for a pipe
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := check(path, f); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// Check is for a file that another program reads.
func Check(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return check(path, f)
}

func check(path string, f *os.File) error {
	mu.Lock()
	defer mu.Unlock()
	file, err := f.Stat()
	if err != nil {
		return err
	}
	if err := ours.check(path, file); err != nil {
		return err
	}
	all, err := parts(path)
	if err != nil {
		return err
	}
	for _, p := range all {
		fi, err := os.Lstat(p)
		if err == nil {
			err = ours.check(p, fi)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
