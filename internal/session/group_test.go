package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// One program that is stopped doesn't wait for the compile of another, and
// takes nothing from the other's that wasn't done.
func TestGroupStops(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "a.c")
	write(t, source, "int a;\n")
	g, s, u := NewGroup(), &Session{tmp: dir}, &unit{Entry: compdb.Entry{Dir: dir, Source: source}, key: "a"}
	running, stopped := make(chan struct{}), errors.New("stopped")
	first, stop := context.WithCancelCause(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := g.compile(first, s, u, "", func() (compiled, error) {
			close(running)
			<-first.Done()
			return compiled{}, context.Cause(first)
		})
		done <- err
	}()
	<-running
	second, end := context.WithTimeoutCause(context.Background(), 10*time.Millisecond, stopped)
	defer end()
	if _, err := g.compile(second, s, u, "", nil); err != stopped {
		t.Errorf("the second got %v", err)
	}
	stop(stopped)
	if err := <-done; err != stopped {
		t.Errorf("the first got %v", err)
	}
	mistake, compiles := errors.New("a mistake"), 0
	for range 2 {
		_, err := g.compile(context.Background(), s, u, "", func() (compiled, error) {
			compiles++
			return compiled{}, mistake
		})
		if err != mistake {
			t.Errorf("then %v", err)
		}
	}
	if compiles != 1 {
		t.Errorf("%d compiles", compiles)
	}
}

// The header and the modules of a project are compiled once for all programs.
func TestGroupHeader(t *testing.T) {
	first, dir := slowly(t, 0, "a.c")
	os.Remove(filepath.Join(dir, "hang"))
	second := &Session{settings: first.settings, tmp: t.TempDir()}
	second.group.Store(first.Lead())
	u := first.units[0]
	u.PCH = filepath.Join(dir, "all.h")
	write(t, u.PCH, "int g(void);\n")
	a, err := first.header(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.header(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Error("the header was compiled again")
	}
	h := first.shared().all[u.SamePCH()]
	h.take(t.Context())
	stopped := errors.New("stopped")
	ctx, end := context.WithTimeoutCause(context.Background(), 10*time.Millisecond, stopped)
	defer end()
	if _, err := second.header(ctx, u); err != stopped {
		t.Errorf("while another program compiles it: %v", err)
	}
	h.leave()
}

// The programs of a group can all begin at the same moment, as after hcc patch.
func TestGroupFasterAtOnce(t *testing.T) {
	t.Setenv("HOTCRAFT_FAST", "")
	for range 2000 {
		g, begin := NewGroup(), make(chan struct{})
		var all sync.WaitGroup
		for i := range 4 {
			s := &Session{units: []*unit{{key: strconv.Itoa(i), Entry: compdb.Entry{Source: "/nowhere.c"}}}}
			s.group.Store(g)
			all.Go(func() {
				<-begin
				s.speedUpAll()
			})
		}
		close(begin)
		all.Wait()
		g.faster.stop()
		g.faster.wg.Wait()
	}
}

// Each program of a group gets its faster compiles, not only the first.
func TestGroupFaster(t *testing.T) {
	t.Setenv("HOTCRAFT_FAST", "")
	g, said := NewGroup(), make(chan string, 4)
	for _, name := range []string{"server", "client"} {
		dir := t.TempDir()
		source := filepath.Join(dir, name+".c")
		write(t, source, "int a;\n")
		u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{"cc", "-c", source}}, key: name}
		s := &Session{tmp: dir, units: []*unit{u}, Notice: func(text string) { said <- name + ": " + text }}
		s.group.Store(g)
		s.speedUpAll()
		s.speedUpAll()
	}
	defer g.faster.wg.Wait()
	defer g.faster.stop()
	for _, name := range []string{"server", "client"} {
		select {
		case text := <-said:
			if want := name + ": saves of " + name + ".c take the normal compile: it doesn't start with headers"; text != want {
				t.Errorf("got %q, want %q", text, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("nothing about %s", name)
		}
	}
}
