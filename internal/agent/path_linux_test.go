package agent

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// quick is a program that only says that it ran.
func quick(t *testing.T, socket string, uid uint32) *exec.Cmd {
	t.Helper()
	dir, err := os.MkdirTemp("", "hotcraft-test-") // every user can reach it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	lib, err := Library(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(lib)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(dir, "agent.so")
	if err := os.WriteFile(copied, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/echo", "ran")
	cmd.Env = []string{"LD_PRELOAD=" + copied, "HOTCRAFT_SOCKET=" + socket}
	if uid != 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
	}
	return cmd
}

// After hcc has ended, another user can take the path of its socket.
func TestPathOfAnother(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can be several users")
	}
	for _, c := range []struct {
		name             string
		listens, program uint32
		knocks           bool
	}{
		{"root's hcc", 0, 65534, true},
		{"the same user", 65534, 65534, true},
		{"another user", 65533, 65534, false},
		{"a user, for root", 65534, 0, false},
	} {
		dir, err := os.MkdirTemp("", "hotcraft-test-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		os.Chmod(dir, 0o777)
		path := filepath.Join(dir, "s")
		var l *net.UnixListener
		up := make(chan error)
		go func() { // the system notes who listens, by thread
			runtime.LockOSThread() // and the thread ends with this
			if _, _, no := syscall.RawSyscall(syscall.SYS_SETRESUID, uintptr(c.listens), uintptr(c.listens), uintptr(c.listens)); no != 0 {
				up <- no
				return
			}
			var err error
			l, err = net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
			up <- err
		}()
		if err := <-up; err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		os.Chmod(path, 0o777)
		knocked := make(chan bool, 1)
		go func() {
			in, err := l.AcceptUnix()
			if err != nil {
				return
			}
			_, _, _, err = ReadKnock(in)
			in.Close()
			knocked <- err == nil
		}()
		out, err := quick(t, path, c.program).CombinedOutput()
		if err != nil || string(out) != "ran\n" {
			t.Errorf("%s: %q, %v", c.name, out, err)
		}
		if got := <-knocked; got != c.knocks {
			t.Errorf("%s: knocked %v", c.name, got)
		}
	}
}

// Somebody who listens but never accepts mustn't hold up the program.
func TestPathFull(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s")
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fd)
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 0); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cmd := quick(t, path, 0)
	stop := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	defer stop.Stop()
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "ran\n" {
		t.Errorf("%q, %v", out, err)
	}
}
