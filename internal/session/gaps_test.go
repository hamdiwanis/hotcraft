package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestGaps(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	put := func(name, text string) {
		os.MkdirAll(filepath.Dir(path(name)), 0o755)
		write(t, path(name), text)
	}
	put("inc/v.h", "")
	put("src/a.c", "#include \"v.h\"\n#if __has_include(\"deep/er/opt.h\")\n#endif\n")
	put("src/b.c", "int b;\n")
	s := &Session{}
	for _, f := range []string{"a.c", "b.c"} {
		u := &unit{Entry: compdb.Entry{Dir: dir, Source: path("src/" + f), Args: []string{"cc", "-Iinc", "-c", "src/" + f}}, objects: []string{path("a.o")}}
		u.last.file = &obj.File{}
		s.units = append(s.units, u)
	}
	a := s.units[0]
	a.deps = []string{path("inc/v.h")}
	filled := func(want ...string) {
		t.Helper()
		s.gaps.scan(s.units)
		if got := s.gaps.filled(); !slices.Equal(got, want) {
			t.Errorf("new files %q, want %q", got, want)
		}
		for _, f := range want {
			if got := s.gaps.gained(map[string]bool{f: true}); len(got) != 1 || !got[a] {
				t.Errorf("%s matters for %v", f, got)
			}
		}
	}
	filled()
	put("src/other.h", "")
	put("inc/deep/x", "")
	filled()
	put("src/v.h", "")
	filled(path("src/v.h"))
	put("src/deep/er/opt.h", "")
	put("inc/deep/er/opt.h", "")
	filled(path("inc/deep/er/opt.h"), path("src/deep/er/opt.h"))
	filled()
	put("src/b.c", "#if __has_include(\"none.h\")\n#endif\n")
	s.units[1].last.file = &obj.File{} // a.c didn't compile
	filled()
	known := a.deps
	compiled := func(more ...string) {
		a.deps, a.last.file = append(slices.Clone(known), more...), &obj.File{}
	}
	os.Remove(path("src/v.h"))
	compiled(path("src/deep/er/opt.h"))
	filled()
	time.Sleep(2 * coarse)
	compiled(path("src/deep/er/opt.h"))
	put("src/v.h", "") // before anybody looked where the unit has gaps now
	filled(path("src/v.h"))
	compiled(path("src/deep/er/opt.h"), path("src/v.h"))
	filled()
	a.deps = known

	missed := func(when string, want bool) {
		t.Helper()
		s.gaps.asked = time.Time{}
		s.gaps.built(s.units)
		if got := s.Removed(path("inc/v.h")); got != want {
			t.Errorf("%s: missed %v, want %v", when, got, want)
		}
	}
	put("a.o", "")
	os.Remove(path("inc/v.h"))
	missed("deleted", true)
	os.Remove(path("a.o"))
	missed("the build was cleaned", false)
	put("a.o", "")
	missed("built again", true)
	put("made.pch", "")
	a.PCH, a.PCHMade = path("pre.h"), path("made.pch")
	old, left := s.Discard([]string{path("inc/v.h")})
	if want := []string{path("a.o"), path("made.pch")}; len(left) > 0 || !slices.Equal(old, want) {
		t.Errorf("discarded %v, left %v", old, left)
	}
	for _, f := range old {
		if fi, err := os.Stat(f); err != nil || !fi.ModTime().Before(time.Unix(2, 0)) {
			t.Errorf("make may take %s as it is: %v", f, err)
		}
	}
	put("a.o", "made again")
	if !Refused(old) || missing(path("a.o")) || !missing(path("made.pch")) || Refused(old) {
		t.Error("a build that doesn't look at times has to find out")
	}
	os.Remove(path("a.o"))
	a.PCHMade = ""
	if _, left := s.Discard([]string{path("other.h"), path("inc/v.h")}); !slices.Equal(left, []string{path("inc/v.h")}) {
		t.Errorf("nobody knows the precompiled file, but the rest is %v", left)
	}
	a.PCH = ""
	missed("the object file was discarded", true)
	a.was.file, a.was.made, a.deps = &obj.File{}, map[string]version{path("inc/v.h"): {}}, nil
	missed("compiled without it, but the program isn't", true)
	a.was.made = nil
	missed("patched", false)
	if s.Removed(path("src/a.c")) {
		t.Error("a source counts as a header")
	}
}

// A save was compiled, and a header came right after that, before anybody looked.
func TestGapFilledBeforeFirstLook(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	os.Mkdir(path("inc"), 0o755)
	write(t, path("inc/v.h"), "")
	write(t, path("a.c"), "#include \"v.h\"\n")
	time.Sleep(3 * coarse)
	u := &unit{Entry: compdb.Entry{Dir: dir, Source: path("a.c"), Args: []string{"cc", "-Iinc", "-c", "a.c"}}, deps: []string{path("inc/v.h")}}
	u.last.file, u.last.began = &obj.File{}, time.Now()
	write(t, path("v.h"), "")
	s := &Session{units: []*unit{u}}
	s.gaps.scan(s.units)
	if got := s.gaps.filled(); !slices.Equal(got, []string{path("v.h")}) {
		t.Errorf("new files %q", got)
	}
}
