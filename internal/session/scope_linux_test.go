package session

import (
	"cmp"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/agent"
)

// The loader takes what it has loaded from the same file, whatever its name.
func TestNeedsByFile(t *testing.T) {
	dir := t.TempDir()
	compile := func(out, text string, flags ...string) string {
		src := filepath.Join(dir, out+".c")
		if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		args := append([]string{"-shared", "-fPIC", "-o", filepath.Join(dir, out), src}, flags...)
		if out, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), args...).CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return filepath.Join(dir, out)
	}
	s := &Session{running: running{Conn: &agent.Conn{}}}
	add := func(path string) uint64 {
		s.loaded = append(s.loaded, agent.Loaded{Image: agent.Image{ID: uint64(len(s.loaded) + 1), From: uint64(len(s.loaded) + 1)}, Path: path})
		return uint64(len(s.loaded))
	}
	a := add(compile("liba-1.so", "int a(void) { return 1; }"))
	if err := os.Symlink("liba-1.so", filepath.Join(dir, "liba.so")); err != nil {
		t.Fatal(err)
	}
	b := add(compile("libb.so", "int a(void); int b(void) { return a(); }", "-L"+dir, "-la"))
	c := add(compile("libc1.so", "int c(void) { return 1; }"))
	if g := s.loads(); !g.together(a, b) || !g.under(a, b) || g.together(a, c) || g.together(b, c) {
		t.Errorf("together: %v %v %v, under: %v", g.together(a, b), g.together(a, c), g.together(b, c), g.under(a, b))
	}
	// A new process numbers them again.
	old := s.loaded
	s.loaded = nil
	c, b, a = add(old[c-1].Path), add(old[b-1].Path), add(old[a-1].Path)
	if g := s.loads(); !g.together(a, b) || g.together(b, c) {
		t.Errorf("after a restart, together: %v %v", g.together(a, b), g.together(b, c))
	}
}
