package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestNearest(t *testing.T) {
	entry := func(object, option string) compdb.Entry {
		return compdb.Entry{Dir: "/b", Source: "/s/new.cpp", Args: []string{"g++", option, "-c", "/s/new.cpp", "-o", object}}
	}
	have := []string{"/b/CMakeFiles/app.dir/src/main.cpp.o", "/b/lib/CMakeFiles/net.dir/net.cpp.o"}
	for _, c := range []struct {
		list []compdb.Entry
		have []string
		want string // option, or "" if it can't tell
	}{
		{[]compdb.Entry{entry("CMakeFiles/tests.dir/src/new.cpp.o", "-DT"), entry("CMakeFiles/app.dir/src/new.cpp.o", "-DA")}, have, "-DA"},
		{[]compdb.Entry{entry("CMakeFiles/app.dir/src/x/new.cpp.o", "-DA"), entry("CMakeFiles/tests.dir/src/x/new.cpp.o", "-DT")}, have, "-DA"},
		{[]compdb.Entry{entry("tests/CMakeFiles/tests.dir/new.cpp.o", "-DT"), entry("lib/CMakeFiles/net.dir/new.cpp.o", "-DN")}, have, "-DN"},
		{[]compdb.Entry{entry("tool/new.o", "-DT"), entry("new.o", "-DA")}, []string{"/b/main.o"}, "-DA"},
		{[]compdb.Entry{entry("tool-new.o", "-DT"), entry("new.o", "-DA")}, []string{"/b/main.o"}, ""},
		{[]compdb.Entry{entry("tool-new.o", "-DT"), entry("new.o", "-DA")}, []string{"/b/new.o"}, "-DA"},
		{[]compdb.Entry{entry("tool-new.o", "-DA"), entry("new.o", "-DA")}, []string{"/b/main.o"}, "-DA"},
		{[]compdb.Entry{entry("new.o", "-DA")}, nil, "-DA"},
	} {
		e, sure := nearest(c.list, c.have)
		if sure != (c.want != "") || sure && e.Args[1] != c.want {
			t.Errorf("%v: %v, %v", c.list, e.Args, sure)
		}
	}
}

// The list of commands has a source before that is there. If it comes while the save is
// patched, hcc must see that it still has to compile it.
func TestListedBeforeItIsThere(t *testing.T) {
	g := startGame(t)
	if err := g.Learn(); err != nil {
		t.Fatal(err)
	}
	late, db := filepath.Join(g.dir, "late.c"), filepath.Join(g.dir, "compile_commands.json")
	b, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	g.write("compile_commands.json", strings.TrimSuffix(string(b), "]")+`,{"directory": "`+g.dir+`", "file": "late.c", "command": "cc -g -c late.c -o late.o"}]`)
	for err = ErrStale; errors.Is(err, ErrStale); time.Sleep(10 * time.Millisecond) {
		_, err = g.Patch(t.Context(), map[string]bool{db: true}, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	if g.Outdated(late) {
		t.Error("it is outdated before it is there")
	}
	g.write("late.c", "int late(void) { return 1; }\n")
	if !g.Outdated(late) {
		t.Error("it isn't outdated, though nothing of it is compiled")
	}
	if _, err := g.Patch(t.Context(), map[string]bool{late: true}, nil); err != nil {
		t.Fatal(err)
	}
	if g.Outdated(late) {
		t.Error("it is outdated after its compile")
	}
}
