package session

import (
	"testing"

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
