package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestSource(t *testing.T) {
	dir := t.TempDir()
	s := &Session{}
	for _, f := range []string{"a/x.cpp", "b/x.cpp", "b/y.cpp"} {
		p := filepath.Join(dir, f)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
		s.units = append(s.units, &unit{Entry: compdb.Entry{Source: p}})
	}
	link := filepath.Join(dir, "link.cpp")
	if err := os.Symlink(filepath.Join(dir, "b/x.cpp"), link); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"y.cpp":                       "b/y.cpp",
		"a/x.cpp":                     "a/x.cpp",
		"./a//x.cpp":                  "a/x.cpp",
		filepath.Join(dir, "b/x.cpp"): "b/x.cpp",
		link:                          "b/x.cpp",
		"x.cpp":                       "give more of the path",
		"cpp":                         "no source file cpp",
		"z.cpp":                       "no source file z.cpp",
	} {
		u, err := s.source(name)
		if err != nil && !strings.Contains(err.Error(), want) || err == nil && u.Source != filepath.Join(dir, want) {
			t.Errorf("%s: %v, %v, want %s", name, u, err, want)
		}
	}
}
