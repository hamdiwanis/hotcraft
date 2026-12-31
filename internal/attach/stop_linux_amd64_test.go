package attach

import (
	"bufio"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/agent"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

// The program goes on, and can be attached to later.
func TestStopped(t *testing.T) {
	stop := errors.New("stop")
	lib := library(t)
	cmd, out := start(t, build(t, "testdata/odd.c"), "handler")
	bufio.NewScanner(out).Scan()
	target, err := Open(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(200*time.Millisecond, func() { cancel(stop) })
	begun := time.Now()
	if _, err := target.Load(ctx, lib); !errors.Is(err, stop) {
		t.Errorf("got %v, want %v", err, stop)
	}
	if d := time.Since(begun); d > time.Second {
		t.Errorf("it took %v", d)
	}
	target.Close()
	if !alive(cmd) || status(target.proc("status"), "TracerPid") != "0" {
		t.Error("the program doesn't go on as before")
	}

	cmd, _ = start(t, build(t, "testdata/spin.c"))
	if target, err = Open(cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Load(ctx, lib); !errors.Is(err, stop) {
		t.Errorf("got %v, want %v", err, stop)
	}
	target.Close()
	target, c, err := attached(cmd.Process.Pid, lib)
	if err != nil {
		t.Fatal(err)
	}
	leave(t, target, c)
	finish(t, cmd)
}

// The program must not stand still for long, whatever it has in memory.
func TestStrange(t *testing.T) {
	lib, dir := library(t), t.TempDir()
	mapped := filepath.Join(dir, "lib.so")
	b, err := os.ReadFile(lib)
	if err := errors.Join(err, os.WriteFile(mapped, b, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		source string
		args   []string
		want   error
	}{
		{"testdata/pipe.c", []string{mapped, mapped + " (deleted)"}, nil},
		{"testdata/tables.c", nil, pause.ErrLong},
	} {
		t.Run(filepath.Base(c.source), func(t *testing.T) {
			cmd, out := start(t, build(t, c.source), c.args...)
			bufio.NewScanner(out).Scan()
			target, err := Open(cmd.Process.Pid)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			var conn *agent.Conn
			go func() {
				var err error
				conn, err = target.Load(context.Background(), lib)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, c.want) {
					t.Errorf("%s: got %v, want %v", c.source, err, c.want)
				}
				if err == nil {
					leave(t, target, conn)
				}
				if !alive(cmd) || status(fmt.Sprintf("/proc/%d/status", cmd.Process.Pid), "TracerPid") != "0" {
					t.Errorf("%s: the program doesn't go on as before", c.source)
				}
			case <-time.After(pause.Longest + 20*time.Second):
				t.Fatalf("%s: hcc and the program hang", c.source)
			}
		})
	}
}

// A thread that waits in the kernel can't be stopped, so hcc tries for a while.
func TestStoppedWaiting(t *testing.T) {
	stop := errors.New("stop")
	lib := library(t)
	cmd, out := start(t, build(t, "testdata/odd.c"), "vfork")
	bufio.NewScanner(out).Scan()
	target, err := Open(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(200*time.Millisecond, func() { cancel(stop) })
	begun := time.Now()
	if _, err := target.Load(ctx, lib); !errors.Is(err, stop) || time.Since(begun) > 3*time.Second {
		t.Errorf("got %v after %v, want %v", err, time.Since(begun), stop)
	}
}

// A file may say that it is larger than all memory.
func TestLimited(t *testing.T) {
	exe, err := os.Open("/proc/self/exe")
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	for left, fine := range map[int64]bool{256 << 20: true, 1 << 10: false} {
		if _, err := elf.NewFile(&limited{exe, &left}); (err == nil) != fine {
			t.Errorf("%d bytes left: %v", left, err)
		}
	}
}

func TestStopGreet(t *testing.T) {
	stop := errors.New("stop")
	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(50*time.Millisecond, func() { cancel(stop) })
	here, there := net.Pipe()
	defer there.Close()
	begun := time.Now()
	if _, err := greet(ctx, here, 1); !errors.Is(err, stop) || time.Since(begun) > time.Second {
		t.Errorf("got %v after %v", err, time.Since(begun))
	}
}
