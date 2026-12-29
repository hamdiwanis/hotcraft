package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Each file has a time from before the build, but some got it after that.
func TestOldTimes(t *testing.T) {
	dir := t.TempDir()
	names := []string{"back", "same", "unknown", "saved"}
	path := func(n string) string { return filepath.Join(dir, n) }
	put := func(name, text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(path(name)+".new", []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path(name)+".new", time.Time{}, at)
		if err := os.Rename(path(name)+".new", path(name)); err != nil {
			t.Fatal(err)
		}
	}
	old, s := time.Now().Add(-time.Hour), &Session{}
	for _, n := range names {
		put(n, "first", old)
		if n != "unknown" {
			s.Note(map[string]bool{path(n): true})
		}
	}
	first := at(path("back"))
	time.Sleep(20 * time.Millisecond)
	put("back", "other", time.Now())
	s.Note(map[string]bool{path("back"): true})
	time.Sleep(20 * time.Millisecond)
	built := time.Now()
	time.Sleep(20 * time.Millisecond)
	for _, n := range names {
		put(n, "first", old)
	}
	put("saved", "first", time.Now())
	var files []string
	for _, n := range names {
		files = append(files, path(n))
	}
	if got, want := newer(files, built), []string{path("back"), path("saved")}; !slices.Equal(got, want) {
		t.Errorf("newer than the build: %q, want %q", got, want)
	}

	s.Note(map[string]bool{path("back"): true})
	for when, want := range map[time.Time]bool{old: true, built: false, time.Now(): true} {
		if got := !saved(map[string]version{path("back"): first}, when); got != want {
			t.Errorf("in its first version at %v: %v", when, got)
		}
		if got := s.view().since(path("back"), when.UnixNano(), first); got != want {
			t.Errorf("with its first text at %v: %v", when, got)
		}
	}
}

// A new name or other rights change nothing in a file.
func TestSavedAfter(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "a.h")
	write(t, file, "one")
	time.Sleep(2 * coarse)
	began := time.Now()
	time.Sleep(2 * coarse)
	if savedAfter(file, began) {
		t.Error("it was saved before")
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if !savedAfter(file, began) {
		t.Error("nobody has read it, so it may be another file")
	}
	os.Remove(file)
	write(t, file, "one")
	read(file)
	time.Sleep(2 * coarse)
	began = time.Now()
	time.Sleep(2 * coarse)
	os.Chmod(file, 0o644)
	if savedAfter(file, began) {
		t.Error("it has the same text")
	}
	write(t, file, "two")
	if !savedAfter(file, began) {
		t.Error("it has another text")
	}
}
