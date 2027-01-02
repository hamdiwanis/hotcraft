//go:build unix

package image

import (
	"bytes"
	"cmp"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func compileTo(t *testing.T, src string, command ...string) (string, []byte) {
	path := filepath.Join(t.TempDir(), "a")
	cmd := exec.Command(command[0], append(command[1:], "-x", "c", "-", "-o", path)...)
	cmd.Stdin = strings.NewReader(src)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return path, b
}

func TestDamagedProgram(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ELF")
	}
	path, b := compileTo(t, "__thread int n; int main(void) { return n; }", cmp.Or(os.Getenv("CC"), "cc"))
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	for i, p := range e.Progs {
		if p.Type == elf.PT_TLS {
			le.PutUint64(b[le.Uint64(b[32:])+56*uint64(i)+48:], 0) // its alignment
		}
	}
	os.WriteFile(path, b, 0o700)
	if im, err := Open(path); err != nil || im.TPOff == 0 {
		t.Errorf("thread-locals without an alignment: %v", err)
	}
}

// Opening a pipe waits until something writes to it.
func TestPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lib.so")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func(){
		"Open":       func() { Open(path) },
		"Look":       func() { Look(path) },
		"Stripped":   func() { Stripped(path) },
		"Imports":    func() { Imports(path, "f") },
		"Needs":      func() { Needs(path) },
		"Same":       func() { Same(path, nil) },
		"UnwinderOf": func() { UnwinderOf(path) },
		"splitOf":    func() { splitOf(path) },
		"readObject": func() { readObject(path) },
		"obj.Open":   func() { obj.Open(path) },
	} {
		done := make(chan struct{})
		go func() { defer close(done); read() }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Errorf("%s waits for the pipe", name)
		}
	}
}

func TestDamagedLibrary(t *testing.T) {
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip(err)
	}
	path, b := compileTo(t, "int g(void); int f(void) { return g(); }", "clang", "-target", "arm64-apple-macos13", "-c")
	m, err := macho.NewFile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if !Imports(path, "_g") || Imports(path, "_h") {
		t.Error("it doesn't import only g")
	}
	at := bytes.Index(b, m.Dysymtab.LoadBytes)
	binary.LittleEndian.PutUint32(b[at+28:], 1<<20) // how many it imports
	os.WriteFile(path, b, 0o600)
	if !Imports(path, "_h") {
		t.Error("it can't be read, and imports nothing")
	}
}
