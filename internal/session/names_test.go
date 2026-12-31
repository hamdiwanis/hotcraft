package session

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// mapping has a session write maps to a folder of the test.
func mapping(t *testing.T) (s *Session, add func(pid uint64) string) {
	was := perfMaps
	t.Cleanup(func() { perfMaps = was })
	perfMaps = t.TempDir()
	self := uint64(os.Getpid())
	s = &Session{tmp: t.TempDir(), running: running{Conn: &agent.Conn{Hello: agent.Hello{PID: self}}}}
	return s, func(pid uint64) string {
		s.Conn.PID = pid
		s.nameForPerf(&link.Patch{Loaded: []*link.Loaded{{Pieces: []link.Piece{
			{Atom: &obj.Atom{Kind: obj.Text, Size: 0x20, Names: []*obj.Sym{{Name: "_Z5scalei"}}}, Addr: 0x1000},
			{Atom: &obj.Atom{Kind: obj.Text, Size: 8, Names: []*obj.Sym{{Name: "main"}}}, Addr: 0x1020},
		}}}})
		return strings.Join(s.Untold(), "\n")
	}
}

const once = "1000 20 scale(int)\n1020 8 main\n"

func TestPerfMap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only perf reads these")
	}
	s, add := mapping(t)
	self, parent := uint64(os.Getpid()), uint64(os.Getppid())
	for i, pid := range []uint64{self, self, parent} {
		if why := add(pid); why != "" {
			t.Fatal(why)
		}
		path := filepath.Join(perfMaps, mapName(pid))
		if b, _ := os.ReadFile(path); string(b) != strings.Repeat(once, i+1) {
			t.Errorf("map %d has %q", i, b)
		}
		if st, err := os.Lstat(path); err != nil || st.Mode() != 0o600 {
			t.Errorf("mode %v, error %v", st.Mode(), err)
		}
	}
	other := &Session{tmp: s.tmp} // as in Again
	other.unname()
	if left, _ := os.ReadDir(perfMaps); len(left) != 2 {
		t.Errorf("another program's end left %v", left)
	}
	s.unname()
	if left, _ := os.ReadDir(perfMaps); len(left) != 0 {
		t.Errorf("%v is still there", left)
	}
}

func TestPerfMapOwner(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("only root patches the programs of others")
	}
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	s, add := mapping(t)
	pid := uint64(cmd.Process.Pid)
	for range 2 {
		if why := add(pid); why != "" {
			t.Error(why)
		}
	}
	st, err := os.Lstat(filepath.Join(perfMaps, mapName(pid)))
	if err != nil {
		t.Fatal(err)
	}
	if of := st.Sys().(*syscall.Stat_t); of.Uid != 65534 || st.Mode() != 0o600 {
		t.Errorf("the map belongs to %d, mode %v", of.Uid, st.Mode())
	}
	s.unname()
	if _, err := os.Lstat(filepath.Join(perfMaps, mapName(pid))); err == nil {
		t.Error("the map is still there")
	}
}

func TestPerfMapOfOthers(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only perf reads these")
	}
	pid := uint64(os.Getpid())
	for name, put := range map[string]func(path, aside string) error{
		"empty":     func(path, _ string) error { return os.WriteFile(path, nil, 0o600) },
		"others":    func(path, _ string) error { return os.WriteFile(path, []byte("9000 8 theirs\n"), 0o600) },
		"added":     func(path, _ string) error { return os.WriteFile(path, []byte(once+"9000 8 theirs\n"), 0o600) },
		"link":      func(path, aside string) error { return os.Symlink(aside, path) },
		"hard link": func(path, aside string) error { return os.Link(aside, path) },
		"pipe":      func(path, _ string) error { return syscall.Mkfifo(path, 0o600) },
	} {
		for _, first := range []bool{true, false} {
			s, add := mapping(t)
			path, aside := filepath.Join(perfMaps, mapName(pid)), filepath.Join(t.TempDir(), "aside")
			os.WriteFile(aside, []byte(once), 0o600)
			if !first && add(pid) != "" {
				t.Fatal("no map")
			}
			os.Remove(path)
			if err := put(path, aside); err != nil {
				t.Fatal(err)
			}
			was, _ := os.Lstat(path)
			if why := add(pid); !strings.HasPrefix(why, "perf won't know") {
				t.Errorf("%s: %q", name, why)
			}
			if why := add(pid); why != "" {
				t.Errorf("%s: said again: %s", name, why)
			}
			s.unname()
			if is, err := os.Lstat(path); err != nil || is.Mode() != was.Mode() || is.Size() != was.Size() {
				t.Errorf("%s: %v became %v", name, was, is)
			}
			if b, _ := os.ReadFile(aside); string(b) != once {
				t.Errorf("%s: wrote %q through a link", name, b)
			}
		}
	}
}

func TestPerfMapWithoutFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only perf reads these")
	}
	s, add := mapping(t)
	pid := uint64(os.Getpid())
	add(pid)
	os.RemoveAll(s.tmp)
	os.Mkdir(s.tmp, 0o700)
	if why := add(pid); why != "" {
		t.Error(why)
	}
	if b, _ := os.ReadFile(filepath.Join(perfMaps, mapName(pid))); string(b) != once+once {
		t.Errorf("the map has %q", b)
	}
	s.unname()
	if left, _ := os.ReadDir(perfMaps); len(left) != 0 {
		t.Errorf("%v is still there", left)
	}
}

// The next hcc clears up after one that was killed, but not for somebody else.
func TestDropMaps(t *testing.T) {
	s, add := mapping(t)
	add(uint64(os.Getpid()))
	if os.Geteuid() == 0 {
		os.Chown(s.tmp, 1, 1)
		if dropMaps(s.tmp); runtime.GOOS == "linux" {
			if left, _ := os.ReadDir(perfMaps); len(left) != 1 {
				t.Error("removed what the folder of another user names")
			}
		}
		os.Chown(s.tmp, 0, 0)
	}
	dropMaps(s.tmp)
	if left, _ := os.ReadDir(perfMaps); len(left) != 0 {
		t.Errorf("%v is still there", left)
	}
}

func TestLabel(t *testing.T) {
	for _, c := range []struct {
		changed []string
		all     int
		want    string
	}{
		{[]string{"scale(int)"}, 1, "scale(int)"},
		{[]string{"operator/(Point, Point)", "scale(int)"}, 3, "operator_(Point, Point) and 2 more"},
		{[]string{`operator""_px(char)`}, 1, "operator___px(char)"},
		{nil, 0, "patch"},
		{nil, 2, "shift() and 1 more"},
		{[]string{strings.Repeat("é", 60)}, 2, strings.Repeat("é", 50) + "… and 1 more"},
	} {
		p := &link.Patch{}
		for _, n := range c.changed {
			p.Redirects = append(p.Redirects, link.Redirect{Name: n})
		}
		for range c.all {
			p.Loaded = append(p.Loaded, &link.Loaded{Pieces: []link.Piece{{Atom: &obj.Atom{Kind: obj.Text, Names: []*obj.Sym{{Name: "_Z5shiftv"}}}}}})
		}
		if got := label(p); got != c.want {
			t.Errorf("%q: %q, want %q", c.changed, got, c.want)
		}
	}
}

// TestPerfMapCopy: hcc can be killed at any moment, and the next one removes
// only a map that the copy has all of.
func TestPerfMapCopy(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only perf reads these")
	}
	s, add := mapping(t)
	self := uint64(os.Getpid())
	size := func(dir string) int64 {
		st, err := os.Stat(filepath.Join(dir, mapName(self)))
		if err != nil {
			return 0
		}
		return st.Size()
	}
	done, short := make(chan bool), make(chan bool)
	go func() {
		was := false
		for {
			select {
			case <-done:
				short <- was
				return
			default:
				there := size(perfMaps)
				was = was || size(s.tmp) < there
			}
		}
	}()
	for range 200 {
		if why := add(self); why != "" {
			t.Fatal(why)
		}
	}
	close(done)
	if <-short {
		t.Error("the copy was shorter than the map")
	}
}
