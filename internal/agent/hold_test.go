package agent

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/pause"
)

const waits = `
#include <dlfcn.h>
#include <stdio.h>
int value = 5;
__attribute__((constructor)) static void early(void) { value += 10; }
int main(void) {
	const char *note = dlsym(RTLD_DEFAULT, "hotcraft_note");
	printf("value %d\n%s\n", value, note);
	return 3;
}
`

// hold starts a program that waits before its own code runs.
func hold(t *testing.T) (c *Conn, value uint64, end func() string) {
	t.Helper()
	c, exe, end := start(t, door(t), waits, nil, "HOTCRAFT_HOLD=1")
	im, err := image.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	k := im.Globals["value"]
	if runtime.GOOS == "darwin" {
		k = im.Globals["_value"]
	}
	return c, k.Addr + c.Slide, end
}

// start builds a program and starts it with the agent. It is killed when the
// test ends.
func start(t *testing.T, l *net.UnixListener, text string, flags []string, env ...string) (c *Conn, exe string, end func() string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "a.c")
	exe = filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	if out, err := exec.Command(cc, append([]string{"-g", "-D_GNU_SOURCE", "-o", exe, src, "-ldl"}, flags...)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lib, err := Library(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), append(env, "HOTCRAFT_SOCKET="+l.Addr().String(), "LD_PRELOAD="+lib, "DYLD_INSERT_LIBRARIES="+lib)...)
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out := make(chan string, 1)
	go func() {
		if err := pause.Wait(cmd); err != nil {
			b.WriteString(err.Error())
		}
		out <- b.String()
	}()
	c = welcome(t, l)
	t.Cleanup(func() {
		c.Close()
		cmd.Process.Kill()
	})
	return c, exe, func() string { return <-out }
}

func door(t *testing.T) *net.UnixListener {
	t.Helper()
	short, err := os.MkdirTemp("", "hc") // a socket's path can't be long
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(short, "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func welcome(t *testing.T, l net.Listener) *Conn {
	t.Helper()
	in, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ReadKnock(in.(*net.UnixConn)); err != nil {
		t.Fatal(err)
	}
	c, err := Welcome(in.(*net.UnixConn), false, false)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBegin(t *testing.T) {
	c, value, end := hold(t)
	if b, err := c.Read(value, 4); err != nil || b[0] != 5 {
		t.Errorf("%v before the program begins, %v", b, err)
	}
	if err := c.Mark(false, nil, Note{PID: 7, More: 1}); err != nil {
		t.Fatal(err)
	}
	if err := c.Begin(nil, []Write{{Addr: value, Prot: image.Read | image.Write, Data: []byte{100, 0, 0, 0}}}); err != nil {
		t.Fatal(err)
	}
	out := end()
	if n, ok := FindNote([]byte(out)); !strings.HasPrefix(out, "value 110\n") || !strings.HasSuffix(out, "\nexit status 3") || !ok || n.PID != 7 || !n.Changed() {
		t.Errorf("%q", out)
	}
}

// Without hotcraft, a program that waits goes on as it was built.
func TestHotcraftGoneBeforeBegin(t *testing.T) {
	c, _, end := hold(t)
	if err := errors.Join(c.Write(c.FirstPool, []byte{1, 2, 3, 4}, true), c.Mark(false, nil, Note{PID: 7, More: 1})); err != nil {
		t.Error(err)
	}
	c.Close()
	if out := end(); out != "value 15\n"+noteMark+"\nexit status 3" {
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

// A patch that can't be written leaves nothing, not even what it says about itself.
func TestWriteFails(t *testing.T) {
	c, _, end := hold(t)
	code := bytes.Repeat([]byte{0, 1, 2, 3}, 4)
	if err := errors.Join(c.Write(c.FirstPool, code, true), c.Mark(true, nil, Note{PID: 5}), c.Mark(false, nil, Note{PID: 7})); err != nil {
		t.Fatal(err)
	}
	const nowhere = 1 << 14
	var why string
	size := uint64(4)
	if runtime.GOARCH == "amd64" {
		size = 5
	}
	for _, jumps := range [][][2]uint64{{{c.FirstPool, c.FirstPool + 8}, {nowhere, nowhere + 8}}, {{nowhere, nowhere + 8}, {c.FirstPool, c.FirstPool + 8}}} {
		if _, err := c.Redirect(Code{Jumps: jumps}, size, nil, &why, nil); !errors.Is(err, ErrRefused) || c.Partly() {
			t.Error(err)
		}
		if b, err := c.Read(c.FirstPool, uint64(len(code))); err != nil || !bytes.Equal(b, code) {
			t.Errorf("the code is % x, %v", b, err)
		}
	}
	if err := c.Begin(nil, nil); err != nil {
		t.Fatal(err)
	}
	if n, ok := FindNote([]byte(end())); !ok || n.PID != 5 {
		t.Errorf("the note is %+v", n)
	}
}
