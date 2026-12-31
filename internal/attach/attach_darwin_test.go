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
