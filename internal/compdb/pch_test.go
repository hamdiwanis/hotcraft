package compdb

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTakePCH(t *testing.T) {
	dir := t.TempDir()
	touch := func(names ...string) {
		for _, n := range names {
			p := filepath.Join(dir, n)
			os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	touch("all.hpp", "b/x/all.hpp.gch", "b/x/all.hpp.pch", "b/p.hxx", "b/p.hxx.gch", "b/c.hxx", "b/c.hxx.pch", "b/config.h", "b/other.gch")
	for _, c := range []struct{ header, use, pch, args, made string }{
		{"-x c++-header -include DIR/b/p.hxx -o p.hxx.gch -c p.hxx.cxx", "-g -include DIR/b/p.hxx -c a.cpp", "b/p.hxx", "-g -c a.cpp", "b/p.hxx.gch"},
		{"-Xclang -emit-pch -x c++-header -o c.hxx.pch -c c.hxx.cxx",
			"-Xclang -include-pch -Xclang DIR/b/c.hxx.pch -Xclang -include -Xclang DIR/b/c.hxx -Xclang -x -c a.cpp", "b/c.hxx", "-Xclang -x -c a.cpp", "b/c.hxx.pch"},
		{"-Ix -o x/all.hpp.gch -c ../all.hpp", "-Ix -include all.hpp -c a.cpp", "all.hpp", "-Ix -c a.cpp", "b/x/all.hpp.gch"},
		{"-Ix -o x/all.hpp.pch -c ../all.hpp", "-Ix -include-pch x/all.hpp.pch -c a.cpp", "all.hpp", "-Ix -c a.cpp", "b/x/all.hpp.pch"},
		{"-xc++-header -oc.hxx.pch c.hxx", "-include config.h -include c.hxx -c a.cpp", "b/c.hxx", "-include config.h -c a.cpp", "b/c.hxx.pch"},
		{"-c a.h", "-include config.h -c a.cpp", "", "-include config.h -c a.cpp", ""},
		{"-c a.h", "-include-pch missing.pch -c a.cpp", "", "-include-pch missing.pch -c a.cpp", ""},
	} {
		var db []map[string]string
		for _, s := range []string{c.header, c.use} {
			f := strings.Fields(s)
			db = append(db, map[string]string{"directory": filepath.Join(dir, "b"), "file": f[len(f)-1], "command": "g++ " + strings.ReplaceAll(s, "DIR", dir)})
		}
		b, _ := json.Marshal(db)
		if err := os.WriteFile(filepath.Join(dir, "compile_commands.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
		e, err := Load(dir, nil)
		if err != nil || len(e) != 1 {
			t.Fatalf("%s: %v, %v", c.header, e, err)
		}
		pch, _ := filepath.Rel(dir, e[0].PCH)
		if got := strings.Join(e[0].Args[1:], " "); got != c.args || pch != c.pch {
			t.Errorf("%s\n got %s, %q\nwant %s, %q", c.use, got, pch, c.args, c.pch)
		}
		if made, _ := filepath.Rel(dir, e[0].PCHMade); made != c.made {
			t.Errorf("%s: made %q, want %q", c.use, made, c.made)
		}
	}
}
