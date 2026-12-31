package compdb

import (
	"strings"
	"testing"
)

func entry(dir, source, args string) Entry {
	return Entry{Dir: dir, Source: source, Args: strings.Fields(args)}
}

func TestFor(t *testing.T) {
	for _, c := range [][3]string{
		{"a.o", "/p/src/b.cpp", "/p/build/b.o"},
		{"CMakeFiles/app.dir/src/a.cpp.o", "/p/src/b.cpp", "/p/build/CMakeFiles/app.dir/src/b.cpp.o"},
		{"CMakeFiles/app.dir/src/a.cpp.o", "/p/src/net/a.cpp", "/p/build/CMakeFiles/app.dir/src/net/a.cpp.o"},
		{"x86-a.o", "/p/src/b.cpp", ""},
	} {
		e := entry("/p/build", "/p/src/a.cpp", "ccache g++ -DX=1 -I ../inc -std=c++17 -MD -MT a.o -MF a.d -o "+c[0]+" -c ../src/a.cpp")
		e.PCH = "/p/inc/all.hpp"
		n := e.For(c[1])
		if n.PCH != e.PCH {
			t.Errorf("another precompiled header: %q", n.PCH)
		}
		if o := n.Object(); o != c[2] {
			t.Errorf("%s of %s: %q, want %q", c[0], c[1], o, c[2])
		}
		got, _, _ := strings.Cut(strings.Join(n.Command("o", "d"), " "), " -g ")
		if want := "ccache g++ -DX=1 -I ../inc -std=c++17"; got != want {
			t.Errorf("%q, want %q", got, want)
		}
		if n := strings.Count(strings.Join(n.Command("o", "d"), " "), ".cpp"); n != 1 {
			t.Errorf("%d sources", n)
		}

		listed := entry("/p/build", c[1], "ccache g++ -DX=1 -I ../inc -std=c++17 -c "+c[1])
		listed.PCH = e.PCH
		if n := e.For(c[1]); !n.Alike(listed) {
			t.Errorf("%v isn't like %v", n.Command("o", "d"), listed.Command("o", "d"))
		}
	}
}

func TestChanged(t *testing.T) {
	const cmd = "g++ -g -O0 -Iinc -c a.cpp -o "
	for _, c := range []struct {
		now, options string
		harmless     bool
	}{
		{cmd + "other/a.o", "", true},
		{"g++ -g -O0 -I inc -c a.cpp", "", true},
		{"g++ -g -O0 -Iinc -DX=1 -c a.cpp", "-DX=1", true},
		{"g++ -g -O0 -Iinc -D X=1 -include x.h -Wall -isystem /q -c a.cpp", "-DX=1 -include x.h -Wall -isystem /q", true},
		{"g++ -O0 -g3 -c a.cpp", "-g3 -g -Iinc", true},
		{"g++ -g -O2 -Iinc -c a.cpp", "-O2 -O0", false},
		{"g++ -g -O0 -Iinc -std=c++20 -c a.cpp", "-std=c++20", false},
		{"g++ -g -O0 -Iinc -fpack-struct -DX -c a.cpp", "-fpack-struct -DX", false},
		{"clang++ -g -O0 -Iinc -c a.cpp", "clang++ g++", false},
		{"g++ -g -O0 -Iinc -Wp,-DX -c a.cpp", "-Wp,-DX", false},
		{"g++ -g -O0 -Iinc -target x -c a.cpp", "-target x", false},
	} {
		old, now := entry("/b", "/b/a.cpp", cmd+"a.o"), entry("/b", "/b/a.cpp", c.now)
		options, harmless := now.Changed(&old)
		if got := strings.Join(options, " "); got != c.options || harmless != c.harmless {
			t.Errorf("%s: %q %v, want %q %v", c.now, got, harmless, c.options, c.harmless)
		}
	}
	old, now := entry("/b", "/b/a.cpp", "g++ -O0 -O2 a.cpp"), entry("/b", "/b/a.cpp", "g++ -O2 -O0 a.cpp")
	if _, harmless := now.Changed(&old); harmless {
		t.Error("the order of -O0 and -O2 doesn't count")
	}
}
