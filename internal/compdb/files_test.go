package compdb

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestFiles(t *testing.T) {
	dir := folder(t, map[string]string{
		"compile_commands.json": "", "a.rsp": "-DK=5 @b.rsp", "b.rsp": "-O1",
		"c.cfg": "# -DNO\n-DC=1 \\\n-DD <CFGDIR>/x @d.rsp $-lm", "d.rsp": "-DE",
	})
	at := time.Now()
	write := func(name, text string) {
		t.Helper()
		at = at.Add(time.Second)
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(path, at, at)
	}
	write("compile_commands.json", `[{"directory": "`+dir+`", "file": "a.c", "command": "cc @a.rsp -c a.c"},
		{"directory": "`+dir+`", "file": "b.c", "command": "clang -DZ --config ./c.cfg -c b.c"},
		{"directory": "`+dir+`", "file": "c.c", "command": "gcc -specs=c.specs -c c.c"}]`)
	write("c.specs", "one")
	files := Files{}
	load := func() []Entry {
		t.Helper()
		list, err := Load(dir, files)
		if err != nil || len(list) != 3 {
			t.Fatal(list, err)
		}
		return list
	}
	first := load()
	args := func(e Entry, want ...string) {
		t.Helper()
		if !slices.Equal(e.Args, want) {
			t.Errorf("%q, want %q", e.Args, want)
		}
	}
	changed := func(want ...string) {
		t.Helper()
		for i, f := range want {
			want[i] = filepath.Join(dir, f)
		}
		if got := files.Changed(); !slices.Equal(got, want) {
			t.Errorf("%q changed, want %q", got, want)
		}
	}
	args(first[0], "cc", "-DK=5", "-O1", "-c", "a.c")
	args(first[1], "clang", "-DC=1", "-DD", dir+"/x", "-DE", "-Wno-unused-command-line-argument", "-DZ", "-c", "b.c")
	changed()

	for _, f := range []string{"a.rsp", "b.rsp", "c.cfg", "d.rsp"} {
		os.Remove(filepath.Join(dir, f))
	}
	changed()
	for i, e := range load() {
		if !e.Alike(first[i]) {
			t.Errorf("%q isn't the same without the files: %q", e.Args, first[i].Args)
		}
	}
	write("b.rsp", "-O1 -DB")
	write("d.rsp", "")
	changed("b.rsp")
	old := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(dir, "d.rsp"), old, old)
	changed("b.rsp", "d.rsp")
	now := load()
	changed()
	if options, harmless := now[0].Changed(&first[0]); !slices.Equal(options, []string{"-DB"}) || !harmless {
		t.Errorf("%q %v", options, harmless)
	}
	if !now[2].Alike(first[2]) || now[2].Lost(&first[2]) {
		t.Error("nothing of c.c changed")
	}
	write("c.specs", "two")
	now = load()
	if options, harmless := now[2].Changed(&first[2]); now[2].Alike(first[2]) || !slices.Equal(options, []string{"c.specs"}) || harmless || !now[2].Lost(&first[2]) {
		t.Errorf("%q %v", options, harmless)
	}
}
