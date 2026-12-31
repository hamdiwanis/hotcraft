package attach

import (
	"encoding/binary"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestGoOn(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	pid := cmd.Process.Pid
	becomes := func(want bool) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); pause.Stopped(pid) != want; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("stopped is %v, want %v", !want, want)
			}
		}
	}
	cmd.Process.Signal(syscall.SIGSTOP)
	becomes(true)
	if _, err := Open(pid); err == nil {
		t.Error("a stopped program isn't refused")
	}
	goOn(pid)
	becomes(false)
}

func TestWake(t *testing.T) {
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // SIGTSTP does nothing in a group without a parent
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	pid := cmd.Process.Pid
	stopped := func(signal syscall.Signal) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); pause.StoppedBy(pid) != signal; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("stopped by %v, want %v", pause.StoppedBy(pid), signal)
			}
		}
	}
	for signal, goesOn := range map[syscall.Signal]bool{syscall.SIGSTOP: true, syscall.SIGTSTP: false} {
		limit := 20 * time.Second
		if !goesOn {
			limit = time.Second
		}
		done := make(chan bool)
		go func() {
			wake(pid, limit)
			close(done)
		}()
		time.Sleep(200 * time.Millisecond)
		cmd.Process.Signal(signal)
		<-done
		if goesOn {
			stopped(0)
			cmd.Process.Signal(signal)
		}
		time.Sleep(100 * time.Millisecond)
		stopped(signal)
		cmd.Process.Signal(syscall.SIGCONT)
		stopped(0)
	}
}

// The agent says why it can't work in the program, and then ends the connection.
func TestRefusal(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := refusal(t.Context(), l, os.Getpid()); err != nil {
		t.Errorf("nobody has said %v", err)
	}
	c, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	const why = "no free memory near the program"
	c.Write(append(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 1), uint32(len(why))), why...))
	c.Close()
	if err := refusal(t.Context(), l, os.Getpid()); err == nil || !strings.Contains(err.Error(), why) {
		t.Errorf("got %v", err)
	}
}
