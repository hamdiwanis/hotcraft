package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const shelfMain = `#include "own.h"
#include <map>
#include <string>
static std::map<std::string, int> seen;
struct shape { virtual ~shape() {} virtual int sides() const { return own; } };
template <class T> T twice(T x) { return x + x; }
int count(const std::string &s) { auto add = [&](int n) { return seen[s] += n; }; return add(twice((int)own)); }
int main() { return count("a") + shape().sides() + (int)seen.size(); }
`

// shelfProject has a C file and a C++ one, whose compiler writes down each compile.
func shelfProject(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cc := filepath.Join(dir, "cxx")
	write(t, cc, "#!/bin/sh\ncase \"$*\" in *main.cpp*-MF*|*-MF*main.cpp*) echo main >> '"+dir+"/log';; *small.c*-MF*|*-MF*small.c*) echo small >> '"+dir+"/log';; esac\nexec c++ \"$@\"\n")
	os.Chmod(cc, 0o700)
	write(t, filepath.Join(dir, "own.h"), "enum { own = 4 };\n")
	write(t, filepath.Join(dir, "main.cpp"), shelfMain)
	write(t, filepath.Join(dir, "small.c"), "static int n;\nint small(void) { return ++n; }\n")
	var db []map[string]any
	for _, f := range []string{"main.cpp", "small.c"} {
		db = append(db, map[string]any{"directory": dir, "file": f, "arguments": []string{cc, "-g", "-c", f, "-o", f + ".o"}})
	}
	b, _ := json.Marshal(db)
	write(t, filepath.Join(dir, "compile_commands.json"), string(b))
	shelfBuild(t, dir)
	return dir
}

func shelfBuild(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("sh", "-c", "c++ -g -c main.cpp -o main.cpp.o && c++ -g -c small.c -o small.c.o && c++ main.cpp.o small.c.o -o app")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// learned starts a session and returns what it found out about each file, and which
// it compiled for that.
func learned(t *testing.T, dir string, keep int64) (map[string]compiled, string) {
	t.Helper()
	os.Remove(filepath.Join(dir, "log"))
	s, err := Prepare(context.Background(), dir, filepath.Join(dir, "app"), Settings{Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	out := map[string]compiled{}
	for _, u := range s.units {
		c := u.last
		c.file.Path, c.made, c.kept, c.since, c.began = "", nil, false, time.Time{}, time.Time{}
		out[filepath.Base(u.Source)] = c
	}
	ran := ""
	b, _ := os.ReadFile(filepath.Join(dir, "log"))
	for _, name := range []string{"main", "small"} {
		if strings.Contains(string(b), name) {
			ran += name + " "
		}
	}
	return out, ran
}

func TestShelf(t *testing.T) {
	dir := shelfProject(t)
	const most = 1 << 30
	kept := func() []string {
		list, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), "hotcraft", "objects", "*"))
		more, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), "Library", "Caches", "hotcraft", "objects", "*"))
		return append(list, more...)
	}
	expect := func(when, want string, keep int64) map[string]compiled {
		t.Helper()
		got, ran := learned(t, dir, keep)
		if strings.TrimSpace(ran) != want {
			t.Errorf("%s: it compiled %q, want %q", when, ran, want)
		}
		return got
	}
	expect("without", "main small", 0)
	if n := len(kept()); n != 0 {
		t.Errorf("%d files are kept though nothing should be", n)
	}
	first := expect("the first time", "main small", most)
	if n := len(kept()); n != 2 {
		t.Errorf("%d files are kept, want 2", n)
	}
	second := expect("the second time", "", most)
	for name, a := range first {
		b := second[name]
		for what, pair := range map[string][2]any{
			"types": {a.types, b.types}, "globals": {a.globals, b.globals}, "headers": {a.all, b.all}, "own headers": {a.deps, b.deps},
			"lambdas": {a.file.Lambdas, b.file.Lambdas}, "places": {a.file.Places, b.file.Places}, "inlined": {a.file.Inlined, b.file.Inlined}, "names": {a.file.Made, b.file.Made},
			"functions": {a.file.Funcs, b.file.Funcs},
		} {
			if !reflect.DeepEqual(pair[0], pair[1]) {
				t.Errorf("%s: other %s from the kept file", name, what)
			}
		}
	}

	write(t, filepath.Join(dir, "own.h"), "enum { own = 5 };\n")
	shelfBuild(t, dir)
	expect("after a header changed", "main", most)
	expect("after that", "", most)
	if n := len(kept()); n != 2 {
		t.Errorf("%d files are kept after an edit, want 2", n)
	}

	t.Setenv("CPATH", dir)
	expect("with another environment", "main small", most)
	os.Unsetenv("CPATH")
	expect("back in the old one", "", most)

	for _, f := range kept() {
		os.Truncate(f, 200)
	}
	expect("after they were damaged", "main small", most)
	expect("after that", "", most)
}

// A header that the compiler would find first now counts too.
func TestShelfNewHeader(t *testing.T) {
	for name, include := range map[string]string{"named": "#include <own.h>", "by a macro": "#define OWN <own.h>\n#include OWN"} {
		t.Run(name, func(t *testing.T) { shelfNewHeader(t, include) })
	}
}

func shelfNewHeader(t *testing.T, include string) {
	dir := shelfProject(t)
	os.Mkdir(filepath.Join(dir, "sub"), 0o700)
	b, _ := os.ReadFile(filepath.Join(dir, "compile_commands.json"))
	write(t, filepath.Join(dir, "main.cpp"), strings.Replace(shelfMain, `#include "own.h"`, include, 1))
	write(t, filepath.Join(dir, "compile_commands.json"), strings.ReplaceAll(string(b), `"-g"`, `"-g","-Isub","-I."`))
	build := func() {
		t.Helper()
		cmd := exec.Command("sh", "-c", "c++ -g -Isub -I. -c main.cpp -o main.cpp.o && c++ -g -c small.c -o small.c.o && c++ main.cpp.o small.c.o -o app")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	build()
	learned(t, dir, 1<<30)
	if _, ran := learned(t, dir, 1<<30); ran != "" {
		t.Fatalf("it compiled %q again", ran)
	}
	write(t, filepath.Join(dir, "sub", "own.h"), "enum { own = 6 };\n")
	build()
	if _, ran := learned(t, dir, 1<<30); ran != "main " {
		t.Errorf("it compiled %q, want main", ran)
	}
}

func TestTidy(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for i := range 5 {
		path := filepath.Join(dir, fmt.Sprintf("%d%s", i, shelfSuffix))
		write(t, path, strings.Repeat("x", 100))
		os.Chtimes(path, now, now.Add(time.Duration(-i)*time.Minute))
	}
	for name, age := range map[string]time.Duration{"new1": 0, "new2": 2 * time.Hour} {
		write(t, filepath.Join(dir, name), "")
		os.Chtimes(filepath.Join(dir, name), now, now.Add(-age))
	}
	tidy(dir, 320)
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	for i := range left {
		left[i] = filepath.Base(left[i])
	}
	if got, want := strings.Join(left, " "), "0.o.gz 1.o.gz 2.o.gz new1"; got != want {
		t.Errorf("%s is left, want %s", got, want)
	}
}
