package compdb

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The header a.h of a linked folder includes "../c.h", which is beside the
// folder that the link leads to.
func TestLinkedFolder(t *testing.T) {
	dir := folder(t, map[string]string{
		"lib/inc/a.h": "#include \"../c.h\"\n", "lib/c.h": "", "app/own/o.h": "", "app/own.h": "",
		"app/main.c": "#include \"own/../own.h\"\n#include \"inc/a.h\"\n", "app/main.d": "main.o: main.c own/../own.h inc/a.h \\\n inc/../c.h own/../gone.h\n",
	})
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(dir, "app")
	if err := os.Symlink("../lib/inc", app+"/inc"); err != nil {
		t.Fatal(err)
	}
	want := []string{app + "/main.c", app + "/own.h", app + "/inc/a.h", dir + "/lib/c.h", app + "/gone.h"}
	if got := Deps(app+"/main.d", app); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	os.WriteFile(app+"/compile_commands.json", []byte(`[{"directory": "`+app+`", "file": "inc/../c.c", "command": "cc -c inc/../c.c"}]`), 0o644)
	if es, err := Load(app, nil); err != nil || len(es) != 1 || es[0].Source != dir+"/lib/c.c" || !es[0].isSource("inc/../c.c") {
		t.Error(es, err)
	}
	s := &Scan{Read: func(p string) []byte { b, _ := os.ReadFile(p); return b }}
	e := &Entry{Dir: app, Source: app + "/main.c", Args: strings.Fields("cc -c main.c")}
	if got, _ := s.Headers(e); !slices.Equal(got, want[1:4]) {
		t.Errorf("%q, want %q", got, want[1:4])
	}
}

func TestDepsQuoted(t *testing.T) {
	dir := folder(t, map[string]string{"a.d": "a.o: a.c /p/c\\#/a$$b.h \\\n /p/d\\:\\ e/x.h\n"})
	want := []string{"/p/a.c", "/p/c#/a$b.h", "/p/d: e/x.h"}
	if got := Deps(dir+"/a.d", "/p"); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
