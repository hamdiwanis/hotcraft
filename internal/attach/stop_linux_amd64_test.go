package attach

import (
	"bufio"
	"context"
	"errors"
	"net"
	"testing"
	"time"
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
