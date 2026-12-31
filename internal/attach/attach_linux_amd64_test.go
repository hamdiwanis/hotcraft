package attach

import (
	"bufio"
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestMain(m *testing.M) {
	if f := os.Getenv("ATTACH_TEST_PROGRAM"); f != "" {
		attacher(f)
	}
	os.Exit(m.Run())
}

func build(t *testing.T, src string, flags ...string) string {
	t.Helper()
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	out := filepath.Join(t.TempDir(), "program")
	args := append([]string{"-g", "-O0", "-pthread", src, "-o", out}, flags...)
	if b, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return out
}

func start(t *testing.T, path string, args ...string) (*exec.Cmd, io.Reader) {
	t.Helper()
	cmd := exec.Command(path, args...)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			pause.Wait(cmd)
		}
	})
	return cmd, out
}

// finish ends a program that checks itself.
func finish(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.Process.Signal(syscall.SIGTERM)
	time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	if err := pause.Wait(cmd); err != nil {
		t.Fatalf("the program noticed something: %v", err)
	}
}

func alive(cmd *exec.Cmd) bool {
	state := status(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid), "State")
	return state != "" && state[0] != 'Z'
}

func library(t *testing.T) string {
	t.Helper()
	lib, err := agent.LateLibrary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return lib
}

func attached(pid int, lib string) (*Target, *agent.Conn, error) {
	target, err := Open(pid)
	if err != nil {
		return nil, nil, err
	}
	c, err := target.Load(context.Background(), lib)
	if err == nil {
		_, err = c.Thread()
	}
	return target, c, err
}

// leave ends the connection and waits until the program has noticed.
func leave(t *testing.T, target *Target, c *agent.Conn) {
	t.Helper()
	c.Close()
	for end := time.Now().Add(10 * time.Second); target.edited(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the agent's thread doesn't end")
		}
	}
	target.Close()
}

// TestRegisters borrows a thread that computes, again and again.
func TestRegisters(t *testing.T) {
	t.Parallel()
	cmd, out := start(t, build(t, "testdata/spin.c"))
	lib := library(t)
	for i := range 50 {
		target, c, err := attached(cmd.Process.Pid, lib)
		if err != nil {
			t.Fatalf("time %d: %v", i, err)
		}
		if i%2 == 0 {
			leave(t, target, c)
			continue
		}
		c.Close()
		target.Close()
	}
	has := make([]byte, 3)
	io.ReadFull(out, has)
	t.Logf("with %s registers", has)
	finish(t, cmd)
}

// TestAligned has functions whose callers can only be found with an expression.
func TestAligned(t *testing.T) {
	t.Parallel()
	cmd, _ := start(t, build(t, "testdata/aligned.c"))
	lib := library(t)
	for i := range 5 {
		target, c, err := attached(cmd.Process.Pid, lib)
		if err != nil {
			t.Fatalf("time %d: %v", i, err)
		}
		leave(t, target, c)
	}
	finish(t, cmd)
}

// leftovers is what a program has: its maps without the heap, open files, and the
// signals that it handles.
func leftovers(t *testing.T, pid int) string {
	t.Helper()
	proc := fmt.Sprintf("/proc/%d/", pid)
	maps, err := os.ReadFile(proc + "maps")
	files, e := os.ReadDir(proc + "fd")
	if err := errors.Join(err, e); err != nil {
		t.Fatal(err)
	}
	pools, copies := 0, 0
	for l := range strings.Lines(string(maps)) {
		var from, to uint64
		fmt.Sscanf(l, "%x-%x", &from, &to)
		if f := strings.Fields(l); len(f) == 5 && to-from >= 16<<20 && from < 0x7f0000000000 {
			pools++
		} else if len(f) > 5 && strings.HasPrefix(f[5], "/memfd:") && strings.Contains(f[1], "x") {
			copies++
		}
	}
	return fmt.Sprintf("%d pools, %d copies, %d files, signals %s", pools, copies, len(files), status(proc+"status", "SigCgt"))
}

// patchAndBack has a function of the program run new code, and then its own again.
func patchAndBack(t *testing.T, path string, c *agent.Conn) {
	t.Helper()
	tid, err := c.Thread()
	if err != nil {
		t.Fatal(err)
	}
	patchAndBackWith(t, path, c, pause.New(int(c.PID), tid))
}

func patchAndBackWith(t *testing.T, path string, c *agent.Conn, p pause.Pauser) {
	t.Helper()
	f, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, _ := f.Symbols()
	i := slices.IndexFunc(syms, func(s elf.Symbol) bool { return s.Name == "on_term" })
	at := c.Slide + syms[i].Value
	was, err := c.Read(at, 5)
	if err != nil {
		t.Fatal(err)
	}
	why := ""
	for _, code := range []agent.Code{
		{Jumps: [][2]uint64{{at, c.FirstPool}}},
		{Back: [][2]uint64{{at, le.Uint64(append(slices.Clone(was), 0, 0, 5))}}},
	} {
		if _, err := c.Redirect(code, 5, p, &why, nil); err != nil || why != "" {
			t.Fatal(err, why)
		}
		if now, err := c.Read(at, 5); err != nil || bytes.Equal(now, was) != (code.Back != nil) {
			t.Fatalf("the function begins with %x, %v", now, err)
		}
	}
}

// slow stops the threads for longer than the agent waits between two looks.
type slow struct{ pause.Pauser }

func (p slow) Do(busy pause.Busy, f func() error) (time.Duration, error) {
	return p.Pauser.Do(busy, func() error {
		time.Sleep(150 * time.Millisecond)
		return f()
	})
}

// Threads are nearly always stopped while they hold the locks of the loader,
// malloc and stdio. The agent must not need one until they go on.
func TestLocksOfStoppedThreads(t *testing.T) {
	t.Parallel()
	cmd, _ := start(t, build(t, "testdata/locks.c"))
	target, c, err := attached(cmd.Process.Pid, library(t))
	if err != nil {
		t.Fatal(err)
	}
	tid, err := c.Thread()
	if err := errors.Join(err, c.HoldLoads()); err != nil {
		t.Fatal(err)
	}
	cmd.Process.Signal(syscall.SIGUSR1)
	p := pause.New(int(c.PID), tid)
	hung := time.AfterFunc(40*time.Second, func() {
		t.Error("the program stands still")
		cmd.Process.Kill()
	})
	for range 10 {
		patchAndBackWith(t, cmd.Path, c, p)
		patchAndBackWith(t, cmd.Path, c, slow{p})
		patchAndBackWith(t, cmd.Path, c, nil)
		_, err := c.Stop(slow{p}, func(_, _ uint64) bool { return false }, func() error { return c.Outside(p, nil, time.Time{}) })
		if err != nil && !errors.As(err, new(*pause.InUse)) {
			t.Fatal(err)
		}
		if _, err := c.Threads(); err != nil {
			t.Fatal(err)
		}
	}
	hung.Stop()
	cmd.Process.Signal(syscall.SIGUSR1)
	leave(t, target, c)
	finish(t, cmd)
}

// The program's own files get the numbers that they would get without hotcraft.
func TestFileNumbers(t *testing.T) {
	t.Parallel()
	cmd, out := start(t, build(t, "testdata/spin.c"))
	bufio.NewScanner(out).Scan() // while it starts, its loader has files open
	low := func() (n []string) {
		files, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", cmd.Process.Pid))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if len(f.Name()) < 3 {
				n = append(n, f.Name())
			}
		}
		return n
	}
	was := low()
	target, c, err := attached(cmd.Process.Pid, library(t))
	if err != nil {
		t.Fatal(err)
	}
	if is := low(); !slices.Equal(is, was) {
		t.Errorf("open files: %q, before %q", is, was)
	}
	leave(t, target, c)
	finish(t, cmd)
}

// TestAgain attaches many times. An agent that has changed something stays as
// it is, and any other is used again.
func TestAgain(t *testing.T) {
	t.Parallel()
	cmd, _ := start(t, build(t, "testdata/spin.c"))
	lib := library(t)
	was := ""
	for i := range 100 {
		target, c, err := attached(cmd.Process.Pid, lib)
		if err != nil {
			t.Fatalf("time %d: %v", i, err)
		}
		pool := c.FirstPool + 64
		if err := c.Write(pool, []byte("new code"), false); err != nil { // of a patch that is refused in the end
			t.Fatal(err)
		}
		if b, err := c.Read(c.FirstPool, 64); err != nil || !bytes.Equal(b, make([]byte, 64)) {
			t.Fatalf("time %d: the memory for new code has %x, %v", i, b, err)
		}
		changes := i == 30 || i == 60
		if changes {
			patchAndBack(t, cmd.Path, c)
		}
		leave(t, target, c)
		b := make([]byte, 8)
		target, err = Open(cmd.Process.Pid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := target.p.mem.ReadAt(b, int64(pool)); changes != (string(b) == "new code") {
			t.Errorf("time %d: the memory for new code has %q, %v", i, b, err)
		}
		target.Close()
		is := leftovers(t, cmd.Process.Pid)
		if was != "" && was != is && !changes && i != 31 && i != 61 {
			t.Fatalf("time %d: %s, before %s", i, is, was)
		}
		was = is
	}
	t.Log(was)
	finish(t, cmd)
}

// TestFull attaches until what stays of each time fills the memory near the
// program.
func TestFull(t *testing.T) {
	t.Parallel()
	cmd, _ := start(t, build(t, "testdata/spin.c"))
	lib := library(t)
	n := 0
	const part = 4 << 20
	left := map[uint64]byte{}
	for ; n < 100; n++ {
		target, c, err := attached(cmd.Process.Pid, lib)
		if err != nil {
			if want := fmt.Sprintf("the memory near the program is full: %d times,", n); n < 50 || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("time %d: %v", n, err)
			}
			break
		}
		for at := c.FirstPool; at < c.FirstPool+c.FirstSize; at += part {
			if left[at] != 0 {
				t.Fatalf("time %d: it gets %#x, which has code of time %d", n, at, left[at])
			}
			if left[at] = byte(n + 1); n%10 == 0 && at > c.FirstPool {
				delete(left, at) // others may take what was never needed
			} else if err := c.Write(at, []byte{left[at]}, true); err != nil {
				t.Fatal(err)
			}
		}
		patchAndBack(t, cmd.Path, c)
		for at, is := range left {
			if b, err := c.Read(at, 1); err != nil || b[0] != is {
				t.Fatalf("time %d: %#x has %x instead of %d, %v", n, at, b, is, err)
			}
		}
		leave(t, target, c)
	}
	if n == 100 {
		t.Error("the memory never got full")
	}
	t.Logf("full after %d times", n)
	finish(t, cmd)
}

// TestAgainFork attaches to forks of a program: one that was made while an hcc
// was there, and one from later.
func TestAgainFork(t *testing.T) {
	t.Parallel()
	cmd, out := start(t, build(t, "testdata/forks.c"))
	lines, lib := bufio.NewScanner(out), library(t)
	lines.Scan()
	fork := func() (pid int) {
		t.Helper()
		cmd.Process.Signal(syscall.SIGUSR1)
		if _, err := fmt.Sscan(scan(lines), &pid); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	target, c, err := attached(cmd.Process.Pid, lib)
	if err != nil {
		t.Fatal(err)
	}
	during := fork()
	leave(t, target, c)
	later := fork()
	for _, x := range []struct{ pid, copies int }{{during, 2}, {later, 1}, {cmd.Process.Pid, 1}} {
		for range 3 {
			target, c, err := attached(x.pid, lib)
			if err != nil {
				t.Fatalf("%+v: %v", x, err)
			}
			if int(c.PID) != x.pid {
				t.Errorf("attached to %d, not %d", c.PID, x.pid)
			}
			leave(t, target, c)
			if is := leftovers(t, x.pid); !strings.Contains(is, fmt.Sprintf(" %d copies", x.copies)) {
				t.Errorf("%+v: %s", x, is)
			}
		}
	}
	finish(t, cmd)
}

func scan(s *bufio.Scanner) string { s.Scan(); return s.Text() }

// TestBusy attaches to programs whose threads nearly always hold the locks
// that loading a library needs.
func TestBusy(t *testing.T) {
	t.Parallel()
	exe, lib := build(t, "testdata/busy.c", "-ldl"), library(t)
	var worst time.Duration
	for i := range 50 {
		cmd, _ := start(t, exe)
		time.Sleep(time.Duration(5+rand.IntN(30)) * time.Millisecond)
		target, c, err := attached(cmd.Process.Pid, lib)
		if err != nil {
			t.Fatalf("program %d: %v", i, err)
		}
		worst = max(worst, target.Stopped)
		if i%2 == 0 {
			leave(t, target, c)
		}
		finish(t, cmd)
	}
	t.Logf("the programs stood still for %v at worst", worst)
}

// TestEveryThread borrows each thread of a program that waits in all kinds of
// system calls and gets signals. No call may return early, and no signal may
// get lost.
func TestEveryThread(t *testing.T) {
	cmd, out := start(t, build(t, "../../e2e/testdata/blocked/blocked.c"))
	lines := bufio.NewScanner(out)
	lines.Scan()
	time.Sleep(100 * time.Millisecond)
	target, err := Open(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	p := target.p
	tasks, _ := os.ReadDir(target.proc("task"))
	borrowed := map[string]int{}
	for range 5 {
		for _, task := range tasks {
			gone := errors.New("it has ended")
			fn, busy := "", error(nil)
			_, err := pause.Borrow(context.Background(), cmd.Process.Pid, 0, func(threads []pause.Stopped) (int, uint64, error) {
				if err := p.look(true); err != nil {
					return 0, 0, err
				}
				i := slices.IndexFunc(threads, func(s pause.Stopped) bool { return fmt.Sprint(s.TID) == task.Name() })
				if i < 0 {
					return 0, 0, gone
				}
				if busy = p.ready(&threads[i].Regs, time.Now().Add(pause.Longest)); busy != nil {
					return 0, 0, pause.ErrBusy // hcc attach tries for as long as this too
				}
				calls, _ := p.calls(&threads[i].Regs, time.Now().Add(pause.Longest))
				for n := 0; n < len(calls) && fn == ""; n++ {
					fn = strings.Join(calls[n].mod.names(calls[n].pc), "/") // glibc 2.43 enters the kernel from a function without a name
				}
				return i, p.unused(), nil
			}, func(b *pause.Borrowed) error {
				defer b.Syscall(syscall.SYS_MUNMAP, b.Region[0], b.Region[1])
				time.Sleep(2 * time.Millisecond) // time for a signal
				if pid, err := b.Call(p.find("getpid")); err != nil || pid != uint64(cmd.Process.Pid) {
					return fmt.Errorf("getpid: %d, %v", pid, err)
				}
				return nil
			})
			if err == nil {
				borrowed[fn]++
			} else if err != gone {
				t.Errorf("thread %s: %v (%v)", task.Name(), err, busy)
			}
		}
	}
	t.Logf("borrowed threads in %v", borrowed)
	from := len(borrowed)
	if from < 5 {
		t.Errorf("only %d kinds of waiting threads were borrowed", from)
	}
	unnoticed(t, cmd, lines)
}

// unnoticed ends a blocked.c and checks that no call returned early.
func unnoticed(t *testing.T, cmd *exec.Cmd, lines *bufio.Scanner) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	cmd.Process.Kill()
	last := ""
	for lines.Scan() {
		if strings.Contains(lines.Text(), "stuck=") {
			last = lines.Text()
		}
	}
	pause.Wait(cmd)
	for _, want := range strings.Fields("poll=0 select=0 sleep=0 read=0 recv=0 epoll=0 sem=0 sigwait=0 semop=0 early=0 lost=0 stuck=0") {
		if !strings.Contains(last+" ", " "+want+" ") {
			t.Errorf("want %s in %q", want, last)
		}
	}
}

// TestKilled kills hotcraft while it works on a thread of the program. The
// thread must find its own way back.
func TestKilled(t *testing.T) {
	cmd, _ := start(t, build(t, "testdata/spin.c"))
	waits, out := start(t, build(t, "../../e2e/testdata/blocked/blocked.c"))
	waiting := bufio.NewScanner(out)
	waiting.Scan()
	time.Sleep(100 * time.Millisecond)
	lib := library(t)
	run := func(mode string, cmd *exec.Cmd) (*exec.Cmd, *bufio.Scanner) {
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), fmt.Sprintf("ATTACH_TEST_PROGRAM=%s:%d", mode, cmd.Process.Pid))
		out, _ := c.StdoutPipe()
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(out)
		if !lines.Scan() || lines.Text() != mode {
			t.Fatalf("the other process says %q", lines.Text())
		}
		return c, lines
	}
	check := func(when string, i int) {
		if !alive(cmd) {
			t.Fatalf("%s %d: the program ended: %v", when, i, cmd.Wait())
		}
	}
	for i := range 5 {
		for _, cmd := range []*exec.Cmd{cmd, waits} {
			c, _ := run("hold", cmd)
			c.Process.Kill()
			c.Wait()
		}
		time.Sleep(20 * time.Millisecond)
		check("hold", i)
	}
	unnoticed(t, waits, waiting)
	for i := range 30 {
		c, _ := run("load", cmd)
		time.Sleep(time.Duration(rand.IntN(20000)) * time.Microsecond)
		c.Process.Kill()
		c.Wait()
		check("load", i)
	}
	time.Sleep(50 * time.Millisecond)
	target, c, err := attached(cmd.Process.Pid, lib)
	if err != nil {
		t.Fatal(err)
	}
	leave(t, target, c)
	finish(t, cmd)
}

// TestRefused tries programs that the agent can't be loaded into safely. They
// must go on.
func TestRefused(t *testing.T) {
	t.Parallel()
	lib := library(t)
	odd := build(t, "testdata/odd.c")
	fixed := build(t, "testdata/odd.c", "-static")
	gone := build(t, "testdata/odd.c")
	named := filepath.Join(t.TempDir(), "ld-musl-x86_64.so.1")
	if err := os.Symlink("/lib64/ld-linux-x86-64.so.2", named); err != nil {
		t.Fatal(err)
	}
	musl := build(t, "testdata/odd.c", "-Wl,--dynamic-linker="+named)
	try := func(want string, cmd *exec.Cmd, out io.Reader) {
		t.Helper()
		bufio.NewScanner(out).Scan()
		_, c, err := attached(cmd.Process.Pid, lib)
		if err == nil {
			c.Close()
			t.Errorf("it was loaded, want %q", want)
		} else if !strings.Contains(err.Error(), want) {
			t.Errorf("%q, want %q", err, want)
		}
		if !alive(cmd) {
			t.Errorf("%s: the program is gone: %v", want, cmd.Wait())
		}
	}
	cmd, out := start(t, odd, "filter")
	try("seccomp", cmd, out)
	cmd, out = start(t, fixed)
	try("statically linked", cmd, out)
	cmd, out = start(t, musl)
	try("uses musl", cmd, out)

	cmd, out = start(t, odd)
	bufio.NewScanner(out).Scan()
	cmd.Process.Signal(syscall.SIGSTOP)
	for status(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid), "State")[0] != 'T' {
		time.Sleep(time.Millisecond)
	}
	try("is stopped", cmd, strings.NewReader(""))

	cmd, out = start(t, gone)
	bufio.NewScanner(out).Scan()
	b, _ := os.ReadFile(gone)
	os.Remove(gone)
	os.WriteFile(gone, b, 0o755)
	try("isn't the file that the program was started from", cmd, strings.NewReader(""))

	cmd, out = start(t, odd)
	bufio.NewScanner(out).Scan()
	target, err := Open(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	mem, _ := os.OpenFile(target.proc("mem"), os.O_WRONLY, 0)
	mem.WriteAt([]byte{0xcc}, int64(target.p.entry))
	mem.Close()
	target.Close()
	try("its code isn't the same as in its file", cmd, strings.NewReader(""))

	cmd, out = start(t, odd, "handler")
	try("in a signal handler", cmd, out)

	cmd, _ = start(t, odd)
	target, c, err := attached(cmd.Process.Pid, lib)
	if err != nil {
		t.Fatal(err)
	}
	defer leave(t, target, c)
	try("already editing", cmd, strings.NewReader(""))

	if _, err := Open(1 << 30); err == nil || !strings.Contains(err.Error(), "there is no program") {
		t.Errorf("a pid that nothing has: %v", err)
	}
}

// TestStarting attaches to programs that have hardly begun.
func TestStarting(t *testing.T) {
	t.Parallel()
	exe, lib := build(t, "testdata/busy.c", "-ldl"), library(t)
	for i := range 30 {
		cmd, _ := start(t, exe)
		target, c, err := attached(cmd.Process.Pid, lib)
		if err != nil {
			t.Fatalf("program %d: %v", i, err)
		}
		leave(t, target, c)
		if !alive(cmd) {
			t.Errorf("program %d is gone: %v", i, cmd.Wait())
		}
		cmd.Process.Kill()
		pause.Wait(cmd)
	}
	for i := range 200 {
		cmd := exec.Command(exe)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		target, err := Open(cmd.Process.Pid)
		if err != nil {
			t.Errorf("program %d: %v", i, err)
		} else {
			target.Close()
		}
		cmd.Process.Kill()
		cmd.Wait()
	}
}

// A program that has called exec wasn't built again.
func TestReplaced(t *testing.T) {
	t.Parallel()
	one, two := build(t, "testdata/relay.c"), build(t, "testdata/relay.c")
	cmd := exec.Command(one, one, two)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	for range 2000 {
		target, err := Open(cmd.Process.Pid)
		if err == nil {
			target.Close()
		} else if strings.Contains(err.Error(), "built again") {
			t.Fatal(err)
		}
	}
	if !alive(cmd) {
		t.Error("the program is gone")
	}
}

// TestOtherUser attaches as root to a program that may not read root's files.
func TestOtherUser(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can start a program of another user")
	}
	dir, err := os.MkdirTemp("", "hotcraft-other-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	exe := filepath.Join(dir, "odd")
	if err := errors.Join(os.Chmod(dir, 0o755), os.Rename(build(t, "testdata/odd.c"), exe)); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	bufio.NewScanner(out).Scan()
	target, c, err := attached(cmd.Process.Pid, library(t))
	if err != nil {
		t.Fatal(err)
	}
	leave(t, target, c)
	if !alive(cmd) {
		t.Errorf("the program is gone: %v", cmd.Wait())
	}
}

// TestLldb runs what loads the agent on macOS, in the program of another user,
// who has the folder.
func TestLldb(t *testing.T) {
	if _, err := exec.LookPath("lldb"); err != nil {
		t.Skip(err)
	}
	dir, err := os.MkdirTemp("", "hotcraft-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	exe, lib, sock := filepath.Join(dir, "app"), filepath.Join(dir, filepath.Base(library(t))), filepath.Join(dir, "s")
	for from, to := range map[string]string{build(t, "testdata/spin.c"): exe, library(t): lib} {
		if b, err := os.ReadFile(from); err != nil || os.WriteFile(to, b, 0o755) != nil {
			t.Fatal(err)
		}
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cmd := exec.Command(exe)
	if os.Geteuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
		if err := errors.Join(os.Chown(lib, 65534, -1), os.Chown(sock, 65534, -1), os.Chown(dir, 65534, -1)); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	for i := range 2 { // the second time, the agent is there already
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		debugger := lldb(ctx, cmd.Process.Pid, lib, sock)
		if args := strings.Join(debugger.Args, " "); strings.Contains(args, dir) {
			t.Errorf("lldb runs something that the program's user can change: %s", args)
		}
		out, err := debugger.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "\nhotcraft: loaded\n") {
			t.Fatalf("time %d: %v\n%s", i, err, out)
		}
		cmd.Process.Signal(syscall.SIGCONT) // on Linux, lldb can leave a program stopped
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		a, err := greet(t.Context(), c, cmd.Process.Pid)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Thread(); err != nil {
			t.Error(err)
		}
		a.Close()
	}
}

// TestNamespace attaches to a program that knows another number of itself: hcc
// would look into the process that really has that number.
func TestNamespace(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("only root can make a PID namespace")
	}
	cmd := exec.Command(build(t, "testdata/odd.c"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Cloneflags: syscall.CLONE_NEWPID}
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	bufio.NewScanner(out).Scan()
	if _, _, err := attached(cmd.Process.Pid, library(t)); err == nil || !strings.Contains(err.Error(), "PID namespace") {
		t.Error(err)
	}
	if !alive(cmd) {
		t.Errorf("the program is gone: %v", cmd.Wait())
	}
}

// TestOtherFiles attaches to a program whose file is only in its own mount
// namespace, as a container's is.
func TestOtherFiles(t *testing.T) {
	if exec.Command("unshare", "-rm", "true").Run() != nil {
		t.Skip("this system doesn't let anyone make a mount namespace")
	}
	exe, dir := build(t, "testdata/odd.c"), t.TempDir()
	cmd := exec.Command("unshare", "-rm", "sh", "-c", `mount -t tmpfs none "$1" && cp "$2" "$1/app" && exec "$1/app"`, "sh", dir, exe)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	if !bufio.NewScanner(out).Scan() {
		t.Fatal("the program didn't start")
	}
	if _, _, err := attached(cmd.Process.Pid, library(t)); err == nil || !strings.Contains(err.Error(), "sees other files") {
		t.Error(err)
	}
	if !alive(cmd) {
		t.Errorf("the program is gone: %v", cmd.Wait())
	}
}

// attacher is a process that gets killed while it works.
func attacher(mode string) {
	mode, pid, _ := strings.Cut(mode, ":")
	lib, err := agent.LateLibrary(context.Background())
	n := 0
	fmt.Sscan(pid, &n)
	switch {
	case err != nil:
	case mode == "load":
		fmt.Println(mode)
		for {
			target, c, err := attached(n, lib)
			if err == nil {
				c.Close()
				for target.edited() {
				}
			}
		}
	case mode == "hold":
		var target *Target
		if target, err = Open(n); err != nil {
			break
		}
		_, err = pause.Borrow(context.Background(), n, 0, func(threads []pause.Stopped) (int, uint64, error) {
			if err := target.p.look(true); err != nil {
				return 0, 0, err
			}
			for i, th := range threads {
				if target.p.ready(&th.Regs, time.Now().Add(pause.Longest)) == nil {
					return i, target.p.unused(), nil
				}
			}
			return 0, 0, pause.ErrBusy
		}, func(b *pause.Borrowed) error {
			code := []byte{0xc3} // ret
			if cpu, _ := os.ReadFile("/proc/cpuinfo"); bytes.Contains(cpu, []byte(" avx ")) {
				code = []byte{0xc5, 0xfc, 0x77, 0xc3} // vzeroall; ret
			}
			if err := b.Write(b.Code, code); err != nil {
				return err
			}
			if _, err := b.Call(b.Code); err != nil {
				return err
			}
			fmt.Println(mode)
			select {}
		})
	}
	fmt.Println(err)
	os.Exit(1)
}

// TestShadowStack uses the text that the kernel writes: few machines have
// shadow stacks yet.
func TestShadowStack(t *testing.T) {
	own, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	var rest []string
	for l := range strings.Lines(string(own)) {
		if !strings.HasPrefix(l, "x86_Thread_features:") {
			rest = append(rest, l)
		}
	}
	path := filepath.Join(t.TempDir(), "status")
	for features, want := range map[string]bool{"": false, "shstk ": true, "shstk wrss ": true} {
		text := strings.Join(rest, "") + "x86_Thread_features:\t" + features + "\nx86_Thread_features_locked:\tshstk wrss \n"
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := shadowed(path); got != want {
			t.Errorf("%q: %v", features, got)
		}
	}
}
