package agent

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/pause"
)

func TestNoCompiler(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("PATH", dir)
	for cc, want := range map[string]string{"": `no C compiler "cc"`, "gcc-99": `no C compiler "gcc-99"`, dir + "/gcc": `no C compiler "` + dir + `/gcc"`} {
		t.Setenv("CC", cc)
		_, err := Library(context.Background())
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "install gcc or clang") {
			t.Errorf("CC=%s: %v", cc, err)
		}
	}
	t.Setenv("CC", "ccache-99 gcc")
	if _, err := Library(t.Context()); err == nil || !strings.Contains(err.Error(), `no C compiler "ccache-99 gcc"`) {
		t.Error(err)
	}
	t.Setenv("CC", filepath.Join(dir, "broken"))
	if err := os.WriteFile(filepath.Join(dir, "broken"), []byte("#!/bin/sh\necho no headers; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Library(context.Background()); err == nil || !strings.Contains(err.Error(), "no headers") {
		t.Error(err)
	}
}

func TestStacks(t *testing.T) {
	end, _ := net.Pipe()
	var b []byte
	for _, v := range []uint64{7, 120, 0, 0x900, 0x800, 2, 0x100, 0x200, 8, 0, 1, 0x500, 0, 1, 0x300} {
		b = le.AppendUint64(b, v)
	}
	got, err := (&Conn{c: end}).stacks(b)
	want := []pause.Stack{{Thread: 7, Ran: 120, At: []uint64{0x100, 0x200}, SP: []uint64{0x900, 0x900}, Low: 0x800}, {Thread: 8, At: []uint64{0x300}, SP: []uint64{0x500}, Cut: true, Lost: true}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	for _, n := range []int{8, 56, len(b) - 8} {
		if got, err := (&Conn{c: end}).stacks(b[:n]); err == nil {
			t.Errorf("%d bytes: %v", n, got)
		}
	}
}

func TestCompilerOfWords(t *testing.T) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	real, err := exec.LookPath(cc)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "my tools")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "cc")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)
	for _, cc := range []string{"env A=1 " + cc, filepath.Join(dir, "cc")} {
		t.Setenv("CC", cc)
		lib, err := Library(t.Context())
		if err != nil {
			t.Fatalf("CC=%s: %v", cc, err)
		}
		if l, err := os.ReadDir(filepath.Dir(lib)); err != nil || len(l) != 1 && cc != filepath.Join(dir, "cc") {
			t.Errorf("CC=%s made %v, %v", cc, l, err)
		}
		tmp := t.TempDir()
		path, err := Preload(lib, tmp)
		if runtime.GOOS == "darwin" {
			tmp = filepath.Dir(lib)
		}
		if err != nil || filepath.Dir(path) != tmp {
			t.Errorf("%s, %v", path, err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
		if _, err := Preload(lib+":", dir); err == nil {
			t.Error("a colon in both paths is fine?")
		}
	}
}

func TestTemporary(t *testing.T) {
	short := t.TempDir()
	t.Setenv("TMPDIR", short)
	limit := len(syscall.RawSockaddrUnix{}.Path)
	if len(short) > limit-50 {
		t.Skip("the test's own folder has a long path")
	}
	dir, err := Temporary()
	if err != nil || filepath.Dir(dir) != short {
		t.Fatal(dir, err)
	}
	refused := 0
	for n := len(short) + 2; n < limit+20; n++ {
		long := filepath.Join(short, strings.Repeat("x", n-len(short)-1))
		os.Mkdir(long, 0o755)
		t.Setenv("TMPDIR", long)
		dir, err := Temporary()
		if err != nil {
			refused++
			if want := "the path of " + long + " is too long for a socket in it; set TMPDIR to a shorter folder"; err.Error() != want {
				t.Fatalf("%v, want %s", err, want)
			}
			if left, _ := os.ReadDir(long); len(left) > 0 {
				t.Fatalf("%v is left", left)
			}
			continue
		}
		for _, name := range []string{"control", "s4294967295/s"} {
			path := filepath.Join(dir, name)
			os.Mkdir(filepath.Dir(path), 0o700)
			l, err := net.Listen("unix", path)
			if err != nil {
				t.Fatalf("%d bytes: %v", len(path), err)
			}
			l.Close()
		}
	}
	if refused == 0 {
		t.Error("no path was too long")
	}
}

func TestLibraryAtOnce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	errs := make(chan error)
	for range 4 {
		go func() {
			_, err := Library(context.Background())
			errs <- err
		}()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}
