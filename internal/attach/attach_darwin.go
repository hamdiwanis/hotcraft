package attach

import (
	"bytes"
	"context"
	"debug/macho"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

//go:embed lldb.py
var script []byte

type target struct {
	kq  int // gets an event when the program ends
	uid int
}

// Open looks at a running program and checks that it can be edited. It changes
// nothing there.
func Open(pid int) (*Target, error) {
	t := &Target{PID: pid}
	switch syscall.Kill(pid, 0) {
	case syscall.ESRCH:
		return nil, fmt.Errorf("there is no program with pid %d", pid)
	case syscall.EPERM:
		return nil, fmt.Errorf("pid %d belongs to another user: run hcc as that user or with sudo", pid)
	}
	const procInfo, ofProcess, path = 336, 2, 11 // what proc_pidpath in libproc uses
	var buf [4096]byte
	if _, _, e := syscall.Syscall6(procInfo, ofProcess, uintptr(pid), path, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); e != 0 {
		return nil, fmt.Errorf("pid %d isn't a program that can be edited: %w", pid, e)
	}
	t.Exe = string(buf[:bytes.IndexByte(buf[:], 0)])
	if _, err := os.Stat(t.Exe); err != nil {
		return nil, fmt.Errorf("the file that the program was started from is gone: %w. Start the program again", err)
	}
	out, err := exec.Command("ps", "-o", "uid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	if t.uid, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
		return nil, err
	}
	if t.kq, err = syscall.Kqueue(); err != nil {
		return nil, err
	}
	end := syscall.Kevent_t{Ident: uint64(pid), Filter: syscall.EVFILT_PROC, Flags: syscall.EV_ADD, Fflags: syscall.NOTE_EXIT}
	if _, err := syscall.Kevent(t.kq, []syscall.Kevent_t{end}, nil, nil); err != nil {
		t.Close()
		return nil, fmt.Errorf("pid %d can't be watched: %w", pid, err)
	}
	return t, nil
}

func (t *Target) Close() { syscall.Close(t.kq) }

// Wait waits until the program ends.
func (t *Target) Wait() {
	var ev [1]syscall.Kevent_t
	for {
		if n, err := syscall.Kevent(t.kq, nil, ev[:], nil); n > 0 || err != nil && err != syscall.EINTR {
			return
		}
	}
}

// Load has lldb load the agent into the program, and returns the connection to
// it.
func (t *Target) Load(lib string) (*agent.Conn, error) {
	// The program may belong to another user than hcc, so it gets the folder.
	dir, err := os.MkdirTemp("", fmt.Sprintf("hotcraft-%d-", os.Getpid())) // cleaned up like a session's
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	b, err := os.ReadFile(lib)
	if err != nil {
		return nil, err
	}
	sock, copied, py := filepath.Join(dir, "s"), filepath.Join(dir, filepath.Base(lib)), filepath.Join(dir, "hotcraft_attach.py")
	if err := errors.Join(os.WriteFile(copied, b, 0o700), os.WriteFile(py, script, 0o600)); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	if os.Geteuid() == 0 {
		if err := errors.Join(os.Chown(copied, t.uid, -1), os.Chown(sock, t.uid, -1), os.Chown(dir, t.uid, -1)); err != nil {
			return nil, err
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "lldb", "--no-lldbinit", "--batch", "-p", strconv.Itoa(t.PID), "-o", "command script import "+py)
	cmd.Env = append(os.Environ(), "HOTCRAFT_ATTACH_LIB="+copied, "HOTCRAFT_ATTACH_SOCKET="+sock)
	start := time.Now()
	out, err := cmd.CombinedOutput()
	t.Stopped = time.Since(start)
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("lldb: %w; it comes with Apple's command line tools: xcode-select --install", err)
	}
	said := ""
	for line := range strings.Lines(string(out)) {
		if s, ok := strings.CutPrefix(line, "hotcraft: "); ok {
			said = strings.TrimSpace(s)
		}
	}
	switch said {
	case "loaded":
	case "":
		return nil, fmt.Errorf("lldb can't look into the program. A program that is signed with the hardened runtime can't be edited; for others, macOS asks for your permission once\n%s", bytes.TrimSpace(out))
	case "edited":
		return nil, errEdited
	default:
		return nil, errors.New(said)
	}
	l.(*net.UnixListener).SetDeadline(time.Now().Add(time.Second))
	c, err := l.Accept()
	if err != nil {
		return nil, err
	}
	a, err := greet(c)
	if err != nil {
		return nil, err
	}
	if err := t.unchanged(a); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

// unchanged fails if the program's code isn't what its file has: then the file
// doesn't say what is running.
func (t *Target) unchanged(a *agent.Conn) error {
	f, err := os.Open(t.Exe)
	if err != nil {
		return err
	}
	defer f.Close()
	m, err := macho.NewFile(f)
	if err != nil {
		return fmt.Errorf("%s: %w", t.Exe, err)
	}
	text := m.Section("__text")
	if text == nil {
		return fmt.Errorf("%s has no code", t.Exe)
	}
	same := func(r io.ReaderAt, at, n uint64) error {
		for off := uint64(0); off < n; off += 1 << 20 {
			want := make([]byte, min(n-off, 1<<20))
			if _, err := r.ReadAt(want, int64(off)); err != nil {
				return err
			}
			got, err := a.Read(at+off, uint64(len(want)))
			if err != nil {
				return err
			}
			if !bytes.Equal(got, want) {
				return errPatched
			}
		}
		return nil
	}
	// The header has a number that each build changes.
	if err := same(f, a.Exe, uint64(32+m.Cmdsz)); err != nil {
		return err
	}
	return same(text, text.Addr+a.Slide, text.Size)
}
