package agent

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/image"
)

const waits = `
#include <stdio.h>
int value = 5;
__attribute__((constructor)) static void early(void) { value += 10; }
int main(void) { printf("value %d\n", value); return 3; }
`

// hold starts a program that waits before its own code runs.
func hold(t *testing.T) (c *Conn, value uint64, end func() string) {
	t.Helper()
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte(waits), 0o644); err != nil {
		t.Fatal(err)
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	if out, err := exec.Command(cc, "-g", "-o", exe, src).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	k := im.Globals["value"]
	if runtime.GOOS == "darwin" {
		k = im.Globals["_value"]
	}
	lib, err := Library()
	if err != nil {
		t.Fatal(err)
	}
	short, err := os.MkdirTemp("", "hc") // a socket's path can't be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	path := filepath.Join(short, "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), "HOTCRAFT_SOCKET="+path, "HOTCRAFT_HOLD=1", "LD_PRELOAD="+lib, "DYLD_INSERT_LIBRARIES="+lib)
	out := make(chan string, 1)
	go func() {
		b, err := cmd.CombinedOutput()
		if err != nil {
			b = append(b, err.Error()...)
		}
		out <- string(b)
	}()
	in, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadKnock(in.(*net.UnixConn)); err != nil {
		t.Fatal(err)
	}
	if c, err = Welcome(in.(*net.UnixConn)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c, k.Addr + c.Slide, func() string { return <-out }
}

func TestBegin(t *testing.T) {
	c, value, end := hold(t)
	if b, err := c.Read(value, 4); err != nil || b[0] != 5 {
		t.Errorf("%v before the program begins, %v", b, err)
	}
	if err := c.Begin(nil, []Write{{Addr: value, Prot: image.Read | image.Write, Data: []byte{100, 0, 0, 0}}}); err != nil {
		t.Fatal(err)
	}
	if out := end(); out != "value 110\nexit status 3" {
		t.Errorf("%q", out)
	}
}

// Without hotcraft, a program that waits goes on as it was built.
func TestHotcraftGoneBeforeBegin(t *testing.T) {
	c, _, end := hold(t)
	if err := c.Write(c.FirstPool, []byte{1, 2, 3, 4}, true); err != nil {
		t.Error(err)
	}
	c.Close()
	if out := end(); out != "value 15\nexit status 3" {
		t.Errorf("%q", out)
	}
}

// A program that got only some of the changes must not run.
func TestBeginFails(t *testing.T) {
	c, value, end := hold(t)
	bad := Write{Addr: 16, Prot: image.Read, Data: []byte{1}}
	if err := c.Begin(nil, []Write{{Addr: value, Prot: image.Read | image.Write, Data: []byte{100, 0, 0, 0}}, bad}); err == nil {
		t.Error("no error")
	}
	if out := end(); out != "exit status 1" {
		t.Errorf("%q", out)
	}
}
