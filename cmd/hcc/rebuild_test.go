package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/watch"
)

func TestMeanwhile(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.h"), filepath.Join(dir, "b.h")
	type build struct {
		late   []string
		text   string // of a.h, after it
		failed bool
		again  bool
	}
	for name, builds := range map[string][]build{
		"the build writes it":          {{[]string{a}, "1", false, true}, {[]string{a}, "2", false, false}},
		"another file":                 {{[]string{a}, "1", false, true}, {[]string{b}, "1", false, true}, {[]string{b}, "1", false, false}},
		"one of the same":              {{[]string{a, b}, "1", false, true}, {[]string{a}, "2", false, false}},
		"it fails with the same text":  {{[]string{a}, "1", true, true}, {[]string{a}, "1", true, false}},
		"it fails with a newer text":   {{[]string{a}, "1", true, true}, {[]string{a}, "2", true, true}, {[]string{a}, "3", false, false}},
		"it fails and writes the file": {{[]string{a}, "1", true, true}, {[]string{a}, "2", true, true}, {[]string{a}, "3", true, true}, {[]string{a}, "4", true, true}, {[]string{a}, "5", true, true}, {[]string{a}, "6", true, false}},
	} {
		var m meanwhile
		for i, c := range builds {
			if err := os.WriteFile(a, []byte(c.text), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := m.again(c.late, c.failed); got != c.again {
				t.Errorf("%s: build %d is followed by another one: %v", name, i+1, got)
			}
		}
	}
}

func TestUnsure(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "some", "a.h")
	now := func(stamp string) time.Duration {
		return unsure(map[string]bool{file: true}, map[string]string{file: stamp})
	}
	if got := now("0 5"); got != time.Second {
		t.Errorf("empty: %v", got)
	}
	if got := now("3 5"); got != 0 {
		t.Errorf("written: %v", got)
	}
	os.Mkdir(filepath.Dir(file), 0o755)
	if got := now(watch.Gone); got != moment {
		t.Errorf("just deleted: %v", got)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Dir(file), old, old)
	if got := now(watch.Gone); got != 0 {
		t.Errorf("deleted before: %v", got)
	}
	os.Remove(filepath.Dir(file))
	if got := now(watch.Gone); got != moment {
		t.Errorf("just deleted with its folder: %v", got)
	}
}
