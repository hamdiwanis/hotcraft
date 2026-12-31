package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

// unhurried has a program of some files whose compiler takes a while. compiled
// returns what the files had in them that it began with.
func unhurried(t *testing.T, jobs int) (s *Session, save func(name string, value string), compiled func() []string) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, text string, mode os.FileMode) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	cc, log := filepath.Join(dir, "cc"), filepath.Join(dir, "log")
	write("cc", "#!/bin/sh\nfor f; do case $f in *.c) grep -o '//.*' $f >> "+log+";; esac; done\nsleep 0.3\nexec cc \"$@\"\n", 0o755)
	s = &Session{tmp: t.TempDir(), basis: newBasis(), settings: Settings{Jobs: jobs}}
	s.Until(context.Background())
	save = func(name, value string) {
		write(name+".c", fmt.Sprintf("#define LOOK(x) __has_include(x)\nint %s() { return %s; } // %s=%s\n", name, value, name, value), 0o644)
		time.Sleep(30 * time.Millisecond)
	}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		save(n, "1")
		s.units = append(s.units, &unit{Entry: compdb.Entry{Dir: dir, Source: filepath.Join(dir, n+".c"), Args: []string{cc, "-c", n + ".c"}}})
	}
	s.basis.add(s.units)
	t.Cleanup(s.basis.close)
	return s, save, func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "// ", "")), "\n")
	}
}

// A file that is saved doesn't wait for the others, whether the background has
// begun with it or not.
func TestAhead(t *testing.T) {
	for _, name := range []string{"a", "e"} { // the last one is compiled first
		s, save, compiled := unhurried(t, 1)
		s.explore()
		for len(compiled()) == 0 || compiled()[0] == "" {
			time.Sleep(time.Millisecond)
		}
		save(name, "2")
		i := slices.IndexFunc(s.units, func(u *unit) bool { return filepath.Base(u.Source) == name+".c" })
		u := s.units[i]
		saved := map[string]bool{u.Source: true}
		made, err := s.sideBySide(saved, s.touches(saved), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := compiled(); !slices.Contains(got, name+"=1") || !slices.Contains(got, name+"=2") || len(got) > 5 {
			t.Errorf("%s is saved: compiled %q", name, got)
		}
		s.basis.halt(context.Background())
		if c := s.basis.found[u]; c.file == nil {
			t.Errorf("%s: nothing to compare with", name)
		}
		before := len(compiled())
		u.last = s.basis.found[u]
		u.take(made)
		if c, errs := s.compile([]*unit{u}); errs[0] != nil || c[0].file == nil || c[0].file == u.was.file || len(compiled()) > before {
			t.Errorf("%s: the new text is compiled once more: %v", name, errs[0])
		}
		u.made = nil
		save(name, "3")
		if u.take(made); u.made != nil {
			t.Errorf("%s: an older text is taken", name)
		}
	}
}

func TestAheadMistake(t *testing.T) {
	s, save, compiled := unhurried(t, 2)
	s.explore()
	save("a", "oops")
	a := map[string]bool{s.units[0].Source: true}
	var m *CompileError
	if _, err := s.Patch(context.Background(), a, nil); !errors.As(err, &m) || !strings.Contains(m.Error(), "oops") {
		t.Errorf("%v", err)
	}
	if n := len(compiled()); n > 6 {
		t.Errorf("a mistake waited for %d compiles", n)
	}
	if u := s.units[0]; !u.pending || u.mistake == nil {
		t.Error("the mistake is forgotten")
	}
	if _, err := s.sideBySide(a, s.touches(a), func() bool { return false }); !errors.Is(err, ErrStale) {
		t.Errorf("another save came: %v", err)
	}
}

// The first compiles may have read a header while it was being saved.
func TestAheadHeader(t *testing.T) {
	s, _, _ := unhurried(t, 2)
	u := s.units[0]
	u.PCH = filepath.Join(u.Dir, "all.h")
	u.deps = []string{u.PCH}
	write(t, u.PCH, "int half(")
	if _, err := s.header(t.Context(), u); err == nil {
		t.Fatal("half of a header compiles")
	}
	write(t, u.PCH, "int half(void);\n")
	saved := map[string]bool{u.PCH: true}
	made, err := s.sideBySide(saved, s.touches(saved), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(made) != 1 || made[0].last.file == nil {
		t.Errorf("the whole header was saved: %v", made[0].mistake)
	}
}
