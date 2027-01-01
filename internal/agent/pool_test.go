package agent

import (
	"cmp"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func connect(t *testing.T, text string, options ...string) *Conn {
	t.Helper()
	lib, err := Library(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "a.c"), filepath.Join(dir, "a")
	if err := os.WriteFile(src, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), append(options, "-o", exe, src)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	l, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	cmd := exec.Command(exe)
	in, _ := cmd.StdinPipe()
	preload := "LD_PRELOAD="
	if runtime.GOOS == "darwin" {
		preload = "DYLD_INSERT_LIBRARIES="
	}
	cmd.Env = append(os.Environ(), "HOTCRAFT_SOCKET="+l.Addr().String(), preload+lib)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
	})
	l.(*net.UnixListener).SetDeadline(time.Now().Add(30 * time.Second))
	return welcome(t, l)
}

// TestNewPool takes pools until no more is in reach, smaller ones at the end.
func TestNewPool(t *testing.T) {
	for _, option := range []string{"-fPIE", "-no-pie"} {
		if option == "-no-pie" && runtime.GOOS != "linux" {
			continue
		}
		t.Run(option, func(t *testing.T) { newPools(t, option) })
	}
}

func newPools(t *testing.T, option string) {
	a := connect(t, "int getchar(void); int main(void) { return getchar(); }", option)
	reach := uint64(1 << 31)
	if runtime.GOARCH == "arm64" {
		reach = 1 << 27
	}
	lo, hi := min(a.Exe, a.FirstPool), max(a.Exe+1<<16, a.FirstPool+a.FirstSize)
	pools := [][2]uint64{{a.FirstPool, a.FirstPool + a.FirstSize}}
	all := a.FirstSize
	for size := a.FirstSize; ; {
		at, err := a.NewPool(lo, hi, size)
		if err != nil && size > 8<<20 {
			size /= 2
			continue
		} else if err != nil {
			t.Log(err)
			break
		}
		for _, p := range pools {
			if at < p[1] && p[0] < at+size {
				t.Fatalf("%#x is in the pool at %#x", at, p[0])
			}
		}
		if err := a.Write(at+size-a.Page, make([]byte, a.Page), true); err != nil {
			t.Fatal(err)
		}
		pools, all = append(pools, [2]uint64{at, at + size}), all+size
		if lo, hi = min(lo, at), max(hi, at+size); hi-lo > reach || a.Exe < 1<<31 && hi > 1<<31 {
			t.Fatalf("a jump from %#x doesn't reach %#x", lo, hi)
		}
	}
	t.Logf("%d pools, %d MiB in all, over %d MiB", len(pools), all>>20, (hi-lo)>>20)
	if all < reach*3/4 {
		t.Error("that is less than there is room for")
	}
}

func TestLargeProgram(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("elsewhere the first pool is in the agent")
	}
	a := connect(t, "int getchar(void); char large[2040u << 20]; int main(void) { return getchar(); }")
	if a.FirstPool+a.FirstSize > a.Exe || a.Exe-a.FirstPool > 100<<20 {
		t.Errorf("the pool at %#x isn't near the start of the program at %#x", a.FirstPool, a.Exe)
	}
	if at, err := a.NewPool(a.FirstPool, a.Exe+2040<<20, a.FirstSize); err == nil {
		t.Errorf("a pool that isn't in reach: %#x", at)
	}
}
