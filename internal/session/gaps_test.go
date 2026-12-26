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

	removed := func(want ...string) {
		t.Helper()
		stamps := map[string]string{}
		for _, f := range s.all.of(s.units) {
			if stamps[f] = "1"; missing(f) {
				stamps[f] = ""
			}
		}
		s.miss(stamps)
		s.gaps.asked = time.Time{}
		s.gaps.built(s.units)
		if got := s.Removed(); !slices.Equal(got, want) {
			t.Errorf("deleted %q, want %q", got, want)
		}
	}
	put("a.o", "")
	os.Remove(path("inc/v.h"))
	removed()
	time.Sleep(lookEvery + 10*time.Millisecond)
	removed(path("inc/v.h"))
	os.Remove(path("a.o")) // the build was cleaned
	removed()
	put("a.o", "")
	removed(path("inc/v.h"))
	s.Tell(map[string]bool{path("inc/v.h"): true})
	removed()
	put("inc/v.h", "")
	removed()
	os.Remove(path("inc/v.h"))
	removed()
	time.Sleep(lookEvery + 10*time.Millisecond)
	removed(path("inc/v.h"))
}
