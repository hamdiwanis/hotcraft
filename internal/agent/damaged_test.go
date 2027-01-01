package agent

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// says connects to a program that answers the first request with b. over is
// closed when hcc lets go of it.
func says(b []byte) (a *Conn, over chan struct{}) {
	here, there := net.Pipe()
	over = make(chan struct{})
	go func() {
		defer close(over)
		there.Read(make([]byte, 1<<10))
		there.Write(b)
		io.Copy(io.Discard, there)
	}()
	return listen(here, false), over
}

func message(kind, says uint32, b []byte) []byte {
	return append(le.AppendUint32(le.AppendUint32(nil, kind), says), b...)
}

var asks = map[string]func(a *Conn) error{
	"Thread":        func(a *Conn) error { _, err := a.Thread(); return err },
	"CrashedBefore": func(a *Conn) error { _, err := a.CrashedBefore(); return err },
	"anyCrashed":    func(a *Conn) error { _, err := a.anyCrashed(); return err },
	"Dlsym":         func(a *Conn) error { _, err := a.Dlsym("x"); return err },
	"DlsymIn":       func(a *Conn) error { _, err := a.DlsymIn(0, "x"); return err },
	"Describe":      func(a *Conn) error { _, err := a.Describe(nil); return err },
	"Call":          func(a *Conn) error { _, err := a.Call(0, 0, 0, 0); return err },
	"Hold":          func(a *Conn) error { _, err := a.Hold(false, 0); return err },
	"Keep":          func(a *Conn) error { _, err := a.Keep(0); return err },
	"NewPool":       func(a *Conn) error { _, err := a.NewPool(0, 0, 0); return err },
	"Claim":         func(a *Conn) error { _, err := a.Claim(); return err },
	"Spare":         func(a *Conn) error { _, err := a.Spare(); return err },
	"Read":          func(a *Conn) error { _, err := a.Read(0, 8); return err },
	"Images":        func(a *Conn) error { _, err := a.Images(); return err },
	"stacks": func(a *Conn) error {
		b, err := a.request(opStacks, nil)
		if err == nil {
			_, err = a.stacks(b)
		}
		return err
	},
}

func TestDamagedAnswer(t *testing.T) {
	for name, ask := range asks {
		a, over := says(message(done, 5, make([]byte, 5)))
		if err := ask(a); err != ErrDamaged {
			t.Errorf("%s: %v", name, err)
		}
		if err := ask(a); err != ErrDamaged {
			t.Errorf("%s, again: %v", name, err)
		}
		<-over
	}
	for name, b := range map[string][]byte{
		"kind":    message(77, 0, nil),
		"length":  message(done, longest+1, nil),
		"loaded":  message(loaded, 0, nil),
		"crashed": message(crashed, 5, make([]byte, 5)),
		"answers": bytes.Repeat(message(done, 0, nil), 3),
	} {
		if name != "answers" {
			a, over := says(b)
			if err := asks["Thread"](a); err != ErrDamaged {
				t.Errorf("%s, first: %v", name, err)
			}
			<-over
		}
		a, over := says(append(message(done, 8, make([]byte, 8)), b...))
		if err := asks["Thread"](a); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		<-over
		if err := asks["Thread"](a); err != ErrDamaged {
			t.Errorf("%s: %v", name, err)
		}
		a.End()
	}
}

// The agent says why it goes before hcc has looked at the last answer.
func TestLastWords(t *testing.T) {
	here, there := net.Pipe()
	a := listen(here, false)
	there.Write(append(message(done, 0, nil), message(failed, 3, []byte("why"))...))
	there.Close()
	<-a.over
	if _, err := a.Thread(); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "why") {
		t.Error(err)
	}
}

// knocks is the connection of a program, and what hcc has of it.
func knocks(t *testing.T) (here, there *net.UnixConn) {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(t.TempDir(), "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c, err := net.Dial("unix", l.Addr().String())
	if err == nil {
		here, err = l.AcceptUnix()
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { here.Close(); c.Close() })
	return here, c.(*net.UnixConn)
}

func TestDamagedGreeting(t *testing.T) {
	hello := func(page, pid int) []byte {
		b, _ := binary.Append(nil, le, Hello{Page: uint64(page), PID: uint64(pid)})
		return message(done, uint32(len(b)), b)
	}
	const other = 1
	for name, c := range map[string]struct {
		says []byte
		want error
	}{
		"fine":           {hello(4096, os.Getpid()), nil},
		"no page size":   {hello(0, os.Getpid()), ErrDamaged},
		"another's pid":  {hello(4096, other), ErrDamaged},
		"unknown kind":   {message(77, 0, nil), ErrDamaged},
		"short greeting": {message(done, 3, make([]byte, 3)), ErrDamaged},
	} {
		here, there := knocks(t)
		there.Write(c.says)
		begun := time.Now()
		if _, err := Welcome(here, false, false); err != c.want {
			t.Errorf("%s: %v", name, err)
		}
		if n := time.Since(begun); n > patience/2 {
			t.Errorf("%s: it took %v", name, n)
		}
	}
	here, there := knocks(t)
	there.Write(append(hello(4096, other), message(77, 0, nil)...))
	a, err := Greet(here)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Thread(); err != ErrDamaged {
		t.Errorf("unknown kind after the greeting: %v", err)
	}
	here, there = knocks(t)
	there.Write([]byte("no such file"))
	there.CloseWrite()
	if _, err := Greet(here); err == nil || err.Error() != "the program can't load the agent: no such file" {
		t.Error(err)
	}
}

// A fork has no time limit any more once hcc serves it.
func TestDamagedFork(t *testing.T) {
	f := new(Conn).Follow(false)
	f.add(change{op: 1})
	here, there := knocks(t)
	there.Write(message(77, 0, nil))
	over := make(chan struct{})
	go func() {
		defer close(over)
		f.Serve(here, &Hello{PID: uint64(os.Getpid())}, os.Getpid())
	}()
	select {
	case <-over:
	case <-time.After(20 * time.Second):
		t.Error("hcc still waits for its answer")
	}
}

// A program that ends right after an answer isn't damaged.
func TestEndAfterAnswer(t *testing.T) {
	here, there := knocks(t)
	a := listen(here, false)
	there.Write(message(done, 8, make([]byte, 8)))
	there.Close()
	<-a.over
	if b, err := a.reply(); err != nil || len(b) != 8 {
		t.Errorf("%d bytes, %v", len(b), err)
	}
	if _, err := a.Thread(); err != ErrGone {
		t.Error(err)
	}
}

func TestDamagedCrash(t *testing.T) {
	crash := func(depth uint64, frames int) []byte {
		b := make([]byte, 8*(9+numRegs+maxMiddle)+frames*(8*(3+numSaved)+nameLen))
		le.PutUint64(b[32:], depth)
		return b
	}
	for _, c := range []struct {
		depth  uint64
		frames int
		ok     bool
	}{{0, 0, true}, {3, 3, true}, {300, 2 * halfFrames, true}, {300, 1, false}, {1, 2, false}, {1 << 63, 0, false}} {
		if err := new(Conn).addCrash(crash(c.depth, c.frames)); (err == nil) != c.ok {
			t.Errorf("%d calls, %d frames: %v", c.depth, c.frames, err)
		}
	}
	a := new(Conn)
	n := 0
	for n < 1<<14 && a.addCrash(crash(0, 0)) == nil {
		n++
	}
	if n != 1<<13 {
		t.Errorf("%d crashes that nobody asked for", n)
	}
}

func TestHugeAnswer(t *testing.T) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for _, size := range []uint32{1<<32 - 1, longest} {
		here, there := net.Pipe()
		a := listen(here, false)
		there.Write(message(done, size, nil))
		time.Sleep(50 * time.Millisecond)
		there.Close()
		<-a.over
	}
	runtime.ReadMemStats(&after)
	if n := (after.TotalAlloc - before.TotalAlloc) >> 20; n > 5 {
		t.Errorf("it took %d MiB", n)
	}
}

func TestRandomAnswers(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 3000 {
		var b []byte
		for range 1 + r.Intn(3) {
			body := make([]byte, r.Intn(5)*r.Intn(100))
			for i := range body {
				if r.Intn(4) == 0 {
					body[i] = byte(r.Intn(256))
				}
			}
			b = append(b, message(uint32(r.Intn(4)), uint32(len(body)), body)...)
		}
		b = append(b, message(77, 0, nil)...)
		for _, ask := range asks {
			a, over := says(b)
			ask(a)
			<-over
		}
	}
}
