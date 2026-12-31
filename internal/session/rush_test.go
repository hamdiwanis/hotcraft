package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// starving has a compiler that gets no processor time in the background.
func starving(t *testing.T, files ...string) (s *Session, dir string) {
	t.Helper()
	s, dir = slowly(t, 0, files...)
	const nice = "ps -o nice= -p "
	now, err := exec.Command("sh", "-c", nice+"$$").Output()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "compiler")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, strings.NewReplacer("*/slow*", "*", "[ -e hang ]", `[ "$(`+nice+`$$)" -gt `+strings.TrimSpace(string(now))+" ]").Replace(string(b)))
	return s, dir
}

func waiting(t *testing.T) context.Context {
	ctx, end := context.WithTimeout(context.WithValue(context.Background(), inFront{}, true), time.Minute)
	t.Cleanup(end)
	return ctx
}

func TestRush(t *testing.T) {
	s, dir := starving(t, "a.c")
	b := newBasis()
	s.basis = b
	defer b.close()
	b.add(s.units)
	s.explore()
	pids := appears(t, filepath.Join(dir, "pids"))
	time.Sleep(1500 * time.Millisecond)
	if now := appears(t, filepath.Join(dir, "pids")); now != pids {
		t.Error("nobody waits, and it began again")
	}
	if err := b.halt(waiting(t)); err != nil || b.found[s.units[0]].file == nil {
		t.Errorf("the compile that a save waits for gets no time: %v", err)
	}
}

func TestRushHeader(t *testing.T) {
	s, dir := starving(t, "a.c")
	u := s.units[0]
	u.PCH = filepath.Join(dir, "all.h")
	write(t, u.PCH, "int g(void);\n")
	first := make(chan *pch, 1)
	go func() {
		p, err := s.header(context.Background(), u)
		if err != nil {
			t.Error(err)
		}
		first <- p
	}()
	appears(t, filepath.Join(dir, "pids"))
	p, err := s.header(waiting(t), u)
	if err != nil {
		t.Fatal(err)
	}
	if <-first != p {
		t.Error("the header was compiled once more")
	}
}

// What one program compiles in the background is what another waits for.
func TestRushGroup(t *testing.T) {
	s, dir := starving(t, "a.c")
	g := NewGroup()
	other := &Session{settings: s.settings, tmp: t.TempDir()}
	s.group.Store(g)
	other.group.Store(g)
	s.basis = newBasis()
	defer s.basis.close()
	s.basis.add(s.units)
	s.explore()
	appears(t, filepath.Join(dir, "pids"))
	defer other.Until(waiting(t))()
	if c, err := other.compileOne(&unit{Entry: s.units[0].Entry, key: s.units[0].key}); err != nil || c.file == nil {
		t.Errorf("the other program's compile gets no time: %v", err)
	}
}
