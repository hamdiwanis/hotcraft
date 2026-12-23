package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/session"
)

// TestThreads replaces 64 functions at once, again and again, while 8
// threads call them without a pause.
func TestThreads(t *testing.T) {
	a := start(t, "8")
	for i := 0; i < 30; i++ {
		said := a.edit("hot.cpp", fmt.Sprintf("#define ADD %d\n", i+1), fmt.Sprintf("#define ADD %d\n", i+2))
		if !strings.Contains(said, "patched h00(int), h01(int)") || !strings.Contains(said, "h77(int)") {
			t.Fatalf("save %d: %s", i, said)
		}
	}
	a.want(a.next(), "bad", "0")
}

// TestFlips switches 64 functions between two versions thousands of times
// under 8 threads.
func TestFlips(t *testing.T) {
	a := build(t)
	exe := filepath.Join(a.dir, "app")
	s, err := session.Prepare(a.dir, exe)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	null, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	stdout := os.Stdout
	os.Stdout = null
	err = s.Start([]string{exe, "8"})
	os.Stdout = stdout
	if err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- s.Cmd.Wait() }()
	defer s.Cmd.Process.Kill()
	hot := filepath.Join(a.dir, "hot.cpp")
	src, _ := os.ReadFile(hot)
	var versions [2][][2]uint64
	for i := range versions {
		os.WriteFile(hot, []byte(strings.Replace(string(src), "ADD 1", fmt.Sprint("ADD ", i+2), 1)), 0o644)
		r, err := s.Patch(map[string]bool{hot: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Patched) != 64 {
			t.Fatalf("patched %d functions", len(r.Patched))
		}
		versions[i] = r.Jumps
	}
	var stopped, worst uint64
	n, end := 0, time.Now().Add(20*time.Second)
	for ; n < 5000 && time.Now().Before(end); n++ {
		ns, err := s.Conn.Redirect(versions[n%2])
		if err != nil {
			select {
			case e := <-exited:
				t.Fatalf("flip %d: %v; the program ended: %v", n, err, e)
			case <-time.After(time.Second):
				t.Fatalf("flip %d: %v", n, err)
			}
		}
		stopped, worst = stopped+ns, max(worst, ns)
	}
	time.Sleep(200 * time.Millisecond)
	select {
	case err := <-exited:
		t.Fatalf("the program ended after %d flips: %v", n, err)
	default:
	}
	t.Logf("%d flips of 64 functions; stopped for %v on average, %v at worst", n, time.Duration(stopped/uint64(n)), time.Duration(worst))
}
