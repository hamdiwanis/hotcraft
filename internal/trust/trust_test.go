package trust

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

type file struct {
	os.FileInfo
	uid  int
	mode fs.FileMode
}

func (f file) Sys() any          { return &syscall.Stat_t{Uid: uint32(f.uid)} }
func (f file) Mode() fs.FileMode { return f.mode }
func (f file) IsDir() bool       { return f.mode.IsDir() }

func TestCircle(t *testing.T) {
	const me, evil, friend = 1000, 1001, 1002
	folder := func(c circle, uid int, mode fs.FileMode) circle {
		c.named(file{uid: uid, mode: fs.ModeDir | mode})
		return c
	}
	for what, c := range map[string]struct {
		circle circle
		uid    int
		mode   fs.FileMode
		want   bool
	}{
		"mine":                          {start(me, ""), me, 0o644, true},
		"mine, for a group":             {start(me, ""), me, 0o664, true},
		"mine, for everybody":           {start(me, ""), me, 0o666, false},
		"mine, in a folder for all":     {folder(start(me, ""), me, 0o777), me, 0o666, true},
		"mine, in /tmp":                 {folder(start(me, ""), 0, 0o777|fs.ModeSticky), me, 0o666, false},
		"a folder for everybody":        {start(me, ""), me, fs.ModeDir | 0o777, false},
		"/tmp":                          {start(me, ""), 0, fs.ModeDir | fs.ModeSticky | 0o777, true},
		"a link":                        {start(me, ""), me, fs.ModeSymlink | 0o777, true},
		"root's":                        {start(me, ""), 0, 0o644, true},
		"another's":                     {start(me, ""), evil, 0o644, false},
		"another's, in my folder":       {folder(start(me, ""), me, 0o755), evil, 0o644, false},
		"another's, in root's folder":   {folder(start(me, ""), 0, 0o755), evil, 0o644, false},
		"another's, in a folder of all": {folder(start(me, ""), me, 0o777), evil, 0o644, false},
		"a friend's, in their folder":   {folder(start(me, ""), friend, 0o755), friend, 0o644, true},
		"another's, for root":           {start(0, ""), evil, 0o644, false},
		"the caller's, for sudo":        {start(0, strconv.Itoa(friend)), friend, 0o644, true},
		"another's, for sudo":           {start(0, strconv.Itoa(friend)), evil, 0o644, false},
		"the variable without sudo":     {start(me, strconv.Itoa(evil)), evil, 0o644, false},
	} {
		if err := c.circle.check("x", file{uid: c.uid, mode: c.mode}); (err == nil) != c.want {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestRead(t *testing.T) {
	was := ours
	defer func() { ours = was }()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := func(name string, mode fs.FileMode) string {
		path := filepath.Join(dir, name)
		if err := errors.Join(os.Mkdir(path, 0o700), os.WriteFile(filepath.Join(path, "f"), []byte("text"), 0o600), os.Chmod(path, mode)); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(path, "f")
	}
	good, open := folder("good", 0o755), folder("open", 0o777)
	link, pipe := filepath.Join(dir, "link"), filepath.Join(dir, "pipe")
	if err := errors.Join(os.Symlink(open, link), syscall.Mkfifo(pipe, 0o666), os.Chmod(pipe, 0o666)); err != nil {
		t.Fatal(err)
	}
	reads := func(path, want string) {
		t.Helper()
		b, err := Read(path)
		cerr := Check(path)
		if want == "" && (err != nil || cerr != nil || string(b) != "text") {
			t.Errorf("%s: %q %v %v", path, b, err, cerr)
		}
		if want != "" && (err == nil || cerr == nil || !strings.Contains(err.Error(), want) || !errors.As(err, new(*Foreign))) {
			t.Errorf("%s: %v %v, want %s", path, err, cerr, want)
		}
	}
	reads(good, "")
	reads(open, "every user can write to "+filepath.Dir(open))
	reads(link, "every user can write to "+filepath.Dir(open))
	reads(pipe, "every user can write to "+pipe)
	if _, err := Read(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Error(err)
	}
	Named(filepath.Dir(open))
	reads(open, "")
	reads(link, "")

	if os.Geteuid() != 0 {
		return // only root can give files away
	}
	ours = start(0, "")
	os.Lchown(link, 1001, 1001)
	os.Chmod(filepath.Dir(open), 0o755)
	reads(link, link+" belongs to ")
	os.Chown(filepath.Dir(good), 1001, 1001)
	reads(good, filepath.Dir(good)+" belongs to ")
	Named(link)
	reads(good, "")
	reads(link, "")
	os.Chown(link, 1002, 1002) // the file
	os.Chown(filepath.Dir(open), 1003, 1003)
	reads(link, link+" belongs to ")
	Named(link)
	reads(link, "")
	reads(open, "")
}
