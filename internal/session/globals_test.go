package session

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const declarations = `
#include <map>
#include <string>
#include <vector>
struct D { D(int); ~D(); int v; };
int f(int);
template <class T> struct H { static D m; };
`

// TestApart adds globals to a file that has some, and checks that what sets
// up the new ones can be told from what already ran.
func TestApart(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("clang on macOS makes a function for each global")
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	const old = `static D a(1);
static std::vector<int> b{1, 2};
D c[2] = {a, 3};
#ifndef FIRST
#define FIRST
#endif
static auto make() { FIRST return [] { return f(9); }; }
static int l = make()();
int use() { return a.v + b.size() + c[1].v + l + make()(); }
`
	for _, c := range []struct{ new, names, why string }{
		{"static D x(1);", "_ZL1x", ""},
		{"D y(f(2)); static D x[2] = {y, 2};", "y _ZL1x", ""},
		{"namespace N { namespace { std::map<int, std::string> x{{1, \"one\"}}; } }", "_ZN1N12_GLOBAL__N_11xE", ""},
		{"std::string x = std::to_string(f(1)) + \"!\";", "_Z1xB5cxx11", ""},
		{"static int x = f(1);", "_ZL1x", ""},
		{"static const int x = f(1); static int *y = new int(f(2));", "_ZL1x _ZL1y", ""},
		{"static const int x = f(1); static int *y = new int(x);", "_ZL1x _ZL1y", "it is const, and they use it"},
		{"static const int x = f(1); static int y = [] { return f(x); }();", "_ZL1x _ZL1y", "it is const, and they use it"},
		{"template <class T> D H<T>::m(7); int more() { return H<int>::m.v; }", "_ZN1HIiE1mE", ""},
		{"inline D x(3);", "x", ""},
		{"static int x = [] { return f(1); }();", "_ZL1x", ""},
		{"static D x(1);\n#define FIRST [] { f(8); }();", "_ZL1x", ""}, // renumbers the lambda that sets up l
		{"static auto x = D(3); static const auto y = f(2);", "_ZL1x _ZL1y", ""},
	} {
		t.Run(c.names, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			u := &unit{Entry: compdb.Entry{Dir: dir, Source: filepath.Join(dir, "m.cpp"), Args: []string{cxx, "-std=c++17", "-c", "m.cpp"}}}
			s := &Session{tmp: dir, exe: newModule("", &image.Image{})}
			s.Until(t.Context())
			prog := s.exe.prog
			compile := func(src string) compiled {
				t.Helper()
				if err := os.WriteFile(u.Source, []byte(declarations+src), 0o600); err != nil {
					t.Fatal(err)
				}
				c, err := s.compileOne(u)
				if err != nil {
					t.Fatal(err)
				}
				return c
			}
			prog.Baseline(u.Source, compile(old).file)
			o := compile(strings.Replace(old, "D c", c.new+"\nD c", 1))
			changes := []link.Change{{Source: u.Source, New: o.file}}
			if !o.file.Merged() {
				return // each global has a function
			}
			if why := link.Match([]link.Part{{Program: prog, Changes: changes}}); why != nil {
				t.Errorf("%s: %q", c.new, why)
				return
			}
			o.file = changes[0].New
			names := prog.Unsplit(changes[0])
			if got := strings.Join(names, " "); got != c.names {
				t.Errorf("%s: %q is new, want %q", c.new, got, c.names)
				return
			}
			f, err := s.apart(u, o, names)
			if err != nil {
				t.Errorf("%s: %v", c.new, err)
				return
			}
			fns, _ := f.Starts()
			was, _ := prog.Objects[u.Source].Starts()
			if !slices.ContainsFunc(fns, func(a *obj.Atom) bool { return f.StartKey(a) == prog.Objects[u.Source].StartKey(was[0]) }) {
				t.Errorf("%s: the other globals' startup code differs", c.new)
			}
			if len(fns) != len(names)+1 {
				t.Errorf("%s: %d startup functions for %d new globals", c.new, len(fns), len(names))
			}
			changes[0].Apart = f
			place(prog, u.Source)
			p, err := prog.Link(changes)
			switch {
			case c.why != "":
				if err == nil || !strings.Contains(err.Error(), c.why) {
					t.Errorf("%s: want %q, got %v", c.new, c.why, err)
				}
			case err != nil:
				t.Errorf("%s: %v", c.new, err)
			case len(p.Inits) != len(names):
				t.Errorf("%s: %d initialisers for %q", c.new, len(p.Inits), names)
			case strings.Contains(strings.Join(p.Idle, " "), "Ul"):
				t.Errorf("%s: nothing uses %q", c.new, p.Idle)
			}
		})
	}
}

// place gives the program's only file made up addresses.
func place(p *link.Program, src string) {
	at := uint64(0x11000)
	p.Locals[src] = map[string]*link.Known{}
	for _, a := range p.Objects[src].Atoms {
		for _, n := range a.Names {
			t, name := p.Locals[src], n.Name
			if n.Global {
				t = p.Globals
			}
			if n.Raw != "" {
				name = n.Raw
			}
			t[name] = &link.Known{Addr: at, Size: a.Size}
		}
		at += a.Size + 64
	}
	p.Globals["__dso_handle"] = &link.Known{Addr: at}
	p.Lookup = func(string) (uint64, error) { return 0xffff000, nil }
	p.Read, p.Page, p.JumpSize = nil, 4096, 5
	p.Code, p.CodeEnd, p.DataAt, p.DataEnd = 0x10000000, 0x18000000, 0x18000000, 0x19000000
}
