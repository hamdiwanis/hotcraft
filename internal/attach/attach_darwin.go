package attach

import (
	"bytes"
	"cmp"
	"context"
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
	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/pause"
	"github.com/hamdiwanis/hotcraft/internal/private"
)

type target struct {
	fd  int // stands for the process
	uid int
}

// Open looks at a running program and checks that it can be edited. It changes
// nothing there.
func Open(pid int) (*Target, error) {
	t := &Target{PID: pid}
	owner, _ := exec.Command("ps", "-o", "user=", "-p", strconv.Itoa(pid)).Output()
	switch syscall.Kill(pid, 0) {
	case syscall.ESRCH:
		return nil, fmt.Errorf("there is no program with pid %d", pid)
	case syscall.EPERM:
		return nil, fmt.Errorf("pid %d belongs to %s: run hcc as that user or with sudo", pid, strings.TrimSpace(string(owner)))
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
	if pause.Stopped(pid) {
		return nil, fmt.Errorf("the program is stopped; let it go on first, with fg or kill -CONT %d", pid)
	}
	out, err := exec.Command("ps", "-o", "uid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	if t.uid, err = strconv.Atoi(strings.TrimSpace(string(out))); err != nil {
		return nil, err
	}
	if t.fd, err = pause.PIDFD(pid); err != nil {
		return nil, fmt.Errorf("pid %d can't be watched: %w", pid, err)
	}
	return t, nil
}

func (t *Target) Close() { syscall.Close(t.fd) }

// Wait waits until the program ends.
func (t *Target) Wait() { pause.WaitFD(t.fd) }

// Load has lldb load the agent into the program, and returns the connection to
// it. Neither ctx nor Ctrl-C stops lldb: the program might stay as it is then.
func (t *Target) Load(stop context.Context, lib string) (*agent.Conn, error) {
	// The program may belong to another user than hcc, so it gets the folder.
	dir, err := agent.Temporary()
	if err != nil {
		return nil, err
	}
	defer private.Remove(dir)
	b, err := os.ReadFile(lib)
	if err != nil {
		return nil, err
	}
	sock, copied := filepath.Join(dir, "s"), filepath.Join(dir, filepath.Base(lib))
	if err := os.WriteFile(copied, b, 0o700); err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		return nil, err
	}
	defer l.Close()
	if os.Geteuid() == 0 {
		if err := errors.Join(os.Lchown(copied, t.uid, -1), os.Lchown(sock, t.uid, -1), os.Lchown(dir, t.uid, -1)); err != nil {
			return nil, err
		}
	}

	said, out, err := t.ask(copied, sock)
	if err != nil {
		return nil, err
	}
	switch said {
	case "loaded":
	case "":
		return nil, fmt.Errorf("lldb can't look into the program. A program that is signed with the hardened runtime can't be edited; for others, macOS asks for your permission once\n%s", out)
	case "edited":
		return nil, edited(t.Note)
	case "patched":
		return nil, left(t.Note)
	default:
		return nil, cmp.Or(refusal(stop, l, t.PID), errors.New(said))
	}
	l.(*net.UnixListener).SetDeadline(time.Now().Add(time.Second))
	c, err := l.Accept()
	if err != nil {
		return nil, err
	}
	a, err := greet(stop, c, t.PID)
	if err != nil {
		return nil, err
	}
	if err := t.unchanged(a); err != nil {
		a.Close()
		return nil, err
	}
	return a, nil
}

// refusal returns why the agent has refused, if it could say so.
func refusal(stop context.Context, l net.Listener, pid int) error {
	l.(*net.UnixListener).SetDeadline(time.Now().Add(100 * time.Millisecond))
	c, err := l.Accept()
	if err != nil {
		return nil
	}
	a, err := greet(stop, c, pid)
	if err == nil {
		a.Close()
	} else if errors.Is(err, agent.ErrRefused) {
		return err
	}
	return nil
}

// ask has lldb look at what earlier hccs have left in the program, and load a
// library unless lib is "". It returns the script's answer and all of the output.
func (t *Target) ask(lib, sock string) (said, out string, err error) {
	const limit = 3 * time.Minute // it can need one to start on a busy machine
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	start := time.Now()
	b, err := lldb(ctx, t.PID, lib, sock).CombinedOutput()
	goOn(t.PID)
	t.Stopped = time.Since(start)
	if ctx.Err() != nil {
		return "", "", fmt.Errorf("lldb wasn't ready after %v, so hcc has stopped it. Try again when the machine is less busy", limit)
	}
	if err != nil && len(b) == 0 {
		return "", "", fmt.Errorf("lldb: %w; it comes with Apple's command line tools: xcode-select --install", err)
	}
	for line := range strings.Lines(string(b)) {
		if s, ok := strings.CutPrefix(line, "hotcraft: "); ok {
			said = strings.TrimSpace(s)
		} else if strings.TrimSpace(line) == "hotcraft's stop is late" {
			go wake(t.PID, 10*time.Second)
		} else {
			t.Note = last(t.Note, []byte(line))
		}
	}
	return said, strings.TrimSpace(string(b)), nil
}

// Left fails if another hcc is editing the program, or has left it changed.
func (t *Target) Left() error {
	said, _, err := t.ask("", "")
	switch said {
	case "edited":
		return edited(t.Note)
	case "patched":
		return left(t.Note)
	}
	return err
}

// goOn wakes the program. The signal that lldb stops it with may come after lldb
// has left, and lldb leaves later than it ends if it was killed.
func goOn(pid int) {
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if !pause.Traced(pid) || time.Now().After(end) {
			syscall.Kill(pid, syscall.SIGCONT)
			return
		}
	}
}

// wake lets the program go on once if a SIGSTOP comes that lldb didn't wait for.
func wake(pid int, limit time.Duration) {
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if !pause.Traced(pid) && pause.StoppedBy(pid) == syscall.SIGSTOP {
			syscall.Kill(pid, syscall.SIGCONT)
			return
		}
	}
}

// unchanged fails if the program's code isn't what its file has: then the file
// doesn't say what is running.
func (t *Target) unchanged(a *agent.Conn) error {
	f, err := os.Open(t.Exe)
	if err != nil {
		return err
	}
	defer f.Close()
	m, err := mac.NewFile(f)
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
