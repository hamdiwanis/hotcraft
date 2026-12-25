package session

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestOlderFiles(t *testing.T) {
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n) }
	built := time.Now().Add(-time.Hour)
	write := func(name, text string, at time.Duration) version {
		if err := os.WriteFile(path(name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path(name), time.Time{}, built.Add(at))
		return versions([]string{path(name)})[path(name)]
	}
	u := &unit{Entry: compdb.Entry{Source: path("a.cpp")}}
	m := &module{built: built, prog: &link.Program{Unsure: map[string]*link.Unsure{}}, parts: map[string]*part{}}
	m.parts[u.Source] = &part{in: m, unit: u}
	s := &Session{exe: m, units: []*unit{u}}
	is := func(what, name string, want bool) {
		t.Helper()
		got := s.older(u, versions([]string{path(name)}))
		if slices.Contains(got, path(name)) != want || len(got) > 1 {
			t.Errorf("%s: %q is older", what, got)
		}
	}

	write("a.cpp", "#include \"dir/new.h\"\nint x\n", -time.Hour)
	first := write("a.h", "int f();\n", -time.Hour)
	time.Sleep(60 * time.Millisecond) // a text that may still change isn't kept
	s.view().text(path("a.h"))
	u.deps, u.last = []string{path("a.h")}, compiled{file: &obj.File{}, made: map[string]version{u.Source: {}, path("a.h"): first}}
	u.made = u.last.made
	is("the same version", "a.h", false)
	write("a.h", "int g();\n", time.Minute)
	is("another text", "a.h", true)
	write("a.h", "int f();\n", 2*time.Minute)
	is("the first text again", "a.h", false)

	// It got a header with a version that was refused.
	write("b.h", "int h();\n", time.Minute)
	is("a header that it doesn't use", "b.h", false)
	u.was, u.deps = u.last, []string{path("a.h"), path("b.h")}
	is("a header that only its new version uses", "b.h", true)
	write("b.h", "int h();\n", -time.Minute)
	is("a header from before the build", "b.h", false)

	// Its new version doesn't compile, so nothing says what it uses.
	os.Mkdir(path("dir"), 0o755)
	write("dir/new.h", "int i();\n", time.Minute)
	is("a header that it includes now", "dir/new.h", false)
	u.made = nil
	is("a header that it includes now, with a mistake", "dir/new.h", true)

	// Nobody knows what the program's code was compiled from.
	m.prog.Unsure[u.Source] = &link.Unsure{}
	is("unknown, but changed since the build", "a.h", false)
	write("a.h", "int j();\n", 3*time.Minute)
	is("unknown, and changed since the build", "a.h", true)
	write("a.h", "int j();\n", -time.Minute)
	is("unknown, from before the build", "a.h", false)

	// It is only in a library that isn't loaded.
	delete(m.parts, u.Source)
	write("a.h", "int k();\n", 4*time.Minute)
	u.lib = true
	is("a library that gets its changes when it is loaded", "a.h", false)
	u.mistake = &CompileError{}
	is("a library with a mistake", "a.h", true)
}

func TestFoundHeaders(t *testing.T) {
	dir := t.TempDir()
	path := func(n string) string { return filepath.Join(dir, n) }
	write := func(name, text string) {
		os.MkdirAll(filepath.Dir(path(name)), 0o755)
		if err := os.WriteFile(path(name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := &Session{}
	e := &compdb.Entry{Source: path("a.cpp"), Dir: dir, Args: []string{"c++", "-Iover", "-Iinc", "-c", "a.cpp"}}
	write("a.cpp", "#include <x.h>\n")
	write("inc/x.h", "#include \"y.h\"\n#if __has_include(<z.h>)\n#endif\n")
	write("inc/y.h", "")
	files := []string{e.Source, path("inc/x.h"), path("inc/y.h")}
	time.Sleep(2 * coarse)
	first, ok := s.found(e, files, time.Now())
	if !ok {
		t.Error("nothing is new")
	}
	is := func(name string, want bool) {
		t.Helper()
		began := time.Now()
		write(name, "")
		if sum, ok := s.found(e, files, began); (sum != first) != want || ok == want {
			t.Errorf("%s: changed %v, seen by a compile from before: %v", name, sum != first, ok)
		}
		os.Remove(path(name))
	}
	is("over/x.h", true)
	is("over/y.h", true)
	is("inc/z.h", true)
	is("over/other.h", false)
	is("y.h", false)
}
