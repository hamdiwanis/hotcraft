package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestNoHeaderList(t *testing.T) {
	s, dir := &Session{tmp: t.TempDir()}, t.TempDir()
	list, e := filepath.Join(dir, "a.d"), &compdb.Entry{Dir: dir, Source: filepath.Join(dir, "a.c"), Args: []string{"cc", "-c", "a.c"}}
	if _, _, err := s.deps(list, e); err == nil {
		t.Error("a compile without a list of headers is as good as one that uses none")
	}
	if err := os.WriteFile(list, []byte("a.o: a.c a.h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if watch, all, err := s.deps(list, e); err != nil || len(watch) != 2 || len(all) != 2 {
		t.Errorf("%q %q %v", watch, all, err)
	}
}
