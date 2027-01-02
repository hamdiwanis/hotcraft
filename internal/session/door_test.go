package session

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

type visitors struct {
	t      *testing.T
	door   *door
	path   string
	socket string
	lib    string
}

// visiting opens a door for a program that sleeps.
func visiting(t *testing.T) *visitors {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("macOS doesn't preload into its own programs")
	}
	dir := t.TempDir()
	v := &visitors{t: t, path: filepath.Join(dir, "app"), socket: filepath.Join(dir, "s")}
	v.build(v.path)
	fi, err := os.Stat(v.path)
	if err != nil {
		t.Fatal(err)
	}
	if v.lib, err = agent.Library(t.Context()); err != nil {
		t.Fatal(err)
	}
	if v.door, err = openDoor(v.socket, v.path, agent.FileOf(fi), false, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { v.door.l.Close() })
	return v
}

// build doesn't copy sleep: some systems have one program for it and many
// others, which goes by its name.
func (v *visitors) build(to string) {
	v.t.Helper()
	os.Remove(to)
	cc := exec.Command("cc", "-x", "c", "-", "-o", to)
	cc.Stdin = strings.NewReader("#include <stdlib.h>\n#include <unistd.h>\nint main(int n, char **args) { sleep(atoi(args[1])); }")
	if b, err := cc.CombinedOutput(); err != nil {
		v.t.Fatalf("%v\n%s", err, b)
	}
}

func (v *visitors) run(args ...string) *exec.Cmd {
	v.t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "HOTCRAFT_SOCKET="+v.socket, Preload()+"="+v.lib)
	if err := cmd.Start(); err != nil {
		v.t.Fatal(err)
	}
	v.t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	return cmd
}

func (v *visitors) comes() *Visit {
	v.t.Helper()
	select {
	case visit := <-v.door.in:
		return visit
	case <-time.After(30 * time.Second):
		v.t.Fatal("the program didn't come")
		return nil
	}
}

func (v *visitors) nobody() {
	v.t.Helper()
	select {
	case visit := <-v.door.in:
		v.t.Fatalf("%d was taken for the program", visit.pid)
	default:
	}
}

func TestDoor(t *testing.T) {
	t.Parallel()
	v := visiting(t)
	other := filepath.Join(filepath.Dir(v.path), "other")
	v.build(other)
	if err := v.run("sh", "-c", other+" 0; true | cat; exit 0").Wait(); err != nil {
		t.Fatal(err)
	}
	v.nobody()

	first := v.run("sh", "-c", "true; "+v.path+" 1000 & echo; wait")
	visit := v.comes()
	if visit.New || visit.pid == first.Process.Pid {
		t.Errorf("not the program that the script started: %+v", visit)
	}
	c, err := agent.Welcome(visit.c, false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if int(c.PID) != visit.pid {
		t.Errorf("connected to %d instead of %d", c.PID, visit.pid)
	}

	short := v.run(v.path, "0")
	late := time.AfterFunc(30*time.Second, func() { short.Process.Kill() })
	if err := short.Wait(); err != nil {
		t.Fatalf("a short one: %v", err)
	}
	late.Stop()
	second := v.run(v.path, "1000")
	for told := false; !told; {
		select {
		case further := <-v.door.more:
			further.Refuse()
			if further.pid == short.Process.Pid {
				continue // it ran for longer than a moment, as on a busy machine
			}
			if told = true; further.pid != second.Process.Pid {
				t.Errorf("told about %d instead of %d", further.pid, second.Process.Pid)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the second one didn't come")
		}
	}
	if second.Process.Kill(); v.door.met()[second.Process.Pid] {
		t.Error("hcc doesn't edit the second one")
	}
	v.nobody()

	if visit.ended() {
		t.Error("it ended too early")
	}
	visit.proc.Kill()
	<-visit.over
	v.build(v.path)
	third := v.run(v.path, "1000")
	if visit = v.comes(); !visit.New || visit.pid != third.Process.Pid {
		t.Errorf("not the new build: %+v", visit)
	}
	visit.Refuse()
}

// A program in a PID namespace of its own says another number than hcc sees.
func TestEnterNamespace(t *testing.T) {
	a, b, err := sockets()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	err = new(Session).connect(&Visit{c: a, k: agent.Knock{PID: 2}, pid: 1000})
	if err == nil {
		t.Fatal("it was taken in")
	}
	if n, err := b.Read(make([]byte, 1)); n != 0 {
		t.Errorf("it got an answer: %v", err)
	}
}

func sockets() (a, b *net.UnixConn, err error) {
	dir, err := os.MkdirTemp("", "hotcraft-test-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	at := &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"}
	l, err := net.ListenUnix("unix", at)
	if err != nil {
		return nil, nil, err
	}
	defer l.Close()
	b, err1 := net.DialUnix("unix", nil, at)
	a, err2 := l.AcceptUnix()
	return a, b, errors.Join(err1, err2)
}

// The next one can come before hcc has noticed the end of the last.
func TestDoorEarly(t *testing.T) {
	v := visiting(t)
	first := v.run(v.path, "100")
	v.comes()
	v.door.mu.Lock()
	v.door.last.over = make(chan struct{})
	v.door.mu.Unlock()
	first.Process.Kill()
	first.Wait()
	second := v.run(v.path, "100")
	if got := v.comes(); got.pid != second.Process.Pid {
		t.Errorf("pid %d came, want %d", got.pid, second.Process.Pid)
	}
}
