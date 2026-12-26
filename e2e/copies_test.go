package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func startCopies(t *testing.T) *app {
	t.Helper()
	a := buildTargets(t, "copies", nil,
		target{library("engine"), []string{"engine.cpp"}, []string{"-fPIC"}, nil},
		target{library("one"), []string{"one.cpp"}, []string{"-fPIC"}, []string{"-lengine"}},
		target{library("two"), []string{"two.cpp"}, []string{"-fPIC"}, []string{"-lengine"}},
		target{"app", []string{"main.cpp"}, nil, []string{"-lengine"}})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	return a
}

// points has a module return the address of something, whose definition the
// first one adds to the header.
func (a *app) points(file, decl, to string) string {
	a.t.Helper()
	if decl != "" {
		a.rewrite("shared.h", "struct Any {};", "struct Any {};\n"+decl)
	}
	name := strings.TrimSuffix(file, ".cpp")
	if name == "main" {
		name = "app"
	}
	return a.edit(file, name+"_where() { return nullptr; }", name+"_where() { return "+to+"; }")
}

// TestCopies adds something that a new build would have once in all modules, to
// one after the other.
func TestCopies(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		decl, to, set string
		again         bool
	}{
		"variable": {"inline int copied = 5;", "&copied", "0", true},
		"static":   {"inline int &copied() { static int c = engine_count(); return c; }", "&copied()", "1", true},
		"template": {"template <class T> struct Copied { static int n; };\ntemplate <class T> int Copied<T>::n = 5;", "&Copied<Any>::n", "0", true},
		"object": {`#include <cstdlib>
#include <cstring>
struct Counts {
	char n[9] = "";
	Counts() {
		if (const char *o = getenv("SET")) strncpy(n, o, 7);
		setenv("SET", strcat(n, "x"), 1);
	}
};
inline Counts copied;`, "&copied", "1", false},
		"function": {"inline int copied(int x) { return x + 1; }", "(const void *)copied", "0", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := startCopies(t)
			first := a.next()
			a.want(first, "same", "----")
			a.patched(a.points("engine.cpp", c.decl, c.to), "engine_where()", "*")
			a.want(a.next(), "same", "-a--", "set", c.set)
			a.patched(a.points("one.cpp", "", c.to), "one_where", "*")
			a.want(a.next(), "same", "-aa-", "set", c.set)
			a.patched(a.points("main.cpp", "", c.to), "app_where()", "*")
			a.want(a.next(), "same", "aaa-", "set", c.set)
			a.points("two.cpp", "", c.to)
			from := len(a.snapshot(&a.log))
			a.touch("two")
			a.patched(a.waitLogFrom(from, "loaded just now"), "two_where")
			a.poll("the second plug-in", func() bool { return a.next()["two"] == "1" })
			a.want(a.next(), "same", "aaaa", "set", c.set, "pid", first["pid"])
			if !c.again {
				return
			}
			a.restart()
			a.poll("the second plug-in again", func() bool { return a.next()["two"] == "1" })
			a.want(a.next(), "same", "aaaa", "set", c.set)
		})
	}
}

// gcc marks what only two plug-ins have, so that the loader has them use one.
// clang doesn't.
func TestCopiesOfPlugins(t *testing.T) {
	t.Parallel()
	a := startCopies(t)
	a.touch("two")
	a.poll("the second plug-in", func() bool { return a.next()["two"] == "1" })
	a.patched(a.points("two.cpp", "inline int copied = 5;", "&copied"), "two_where")
	said := a.points("one.cpp", "", "&copied")
	if runtime.GOOS == "darwin" {
		contains(t, said, "hcc can't tell whether a new build would have one copied for ")
		return
	}
	a.patched(said, "one_where")
	want, alone := "--aa", "---a"
	if strings.Contains(env("CXX", "c++"), "clang") {
		want = "--ab"
	}
	a.want(a.next(), "same", want)
	a.touch("no-one")
	a.poll("the first plug-in to be closed", func() bool { return a.next()["same"] == alone })
	if err := os.Remove(filepath.Join(a.dir, "no-one")); err != nil {
		t.Fatal(err)
	}
	a.poll("the first plug-in to come back", func() bool { return a.next()["same"] == want })

	// Now all would use one.
	said = a.points("engine.cpp", "", "&copied")
	if want == "--ab" {
		contains(t, said, "not patched", " a copied of their own, and a new build would have only one")
		return
	}
	a.patched(said, "engine_where()")
	a.want(a.next(), "same", "-aaa")
}

// TestCopiesRestart loads plug-ins the other way round after a restart: first the
// one that was linked with the other.
func TestCopiesRestart(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("hcc can't tell there whether plug-ins share something")
	}
	t.Parallel()
	a := buildTargets(t, "copies", nil,
		target{library("engine"), []string{"engine.cpp"}, []string{"-fPIC"}, nil},
		target{library("one"), []string{"one.cpp"}, []string{"-fPIC"}, []string{"-lengine"}},
		target{library("two"), []string{"two.cpp"}, []string{"-fPIC"}, []string{"-Wl,--no-as-needed", "-lone", "-lengine"}},
		target{"app", []string{"main.cpp"}, nil, []string{"-lengine"}})
	a.start(os.Getenv("HOTCRAFT_FAST"), nil, a.dir)
	a.touch("two")
	a.poll("the second plug-in", func() bool { return a.next()["two"] == "1" })
	a.patched(a.points("one.cpp", "inline int copied(int x) { return x + 1; }", "(const void *)copied"), "one_where")
	a.patched(a.points("two.cpp", "", "(const void *)copied"), "two_where")
	a.want(a.next(), "same", "--ab")
	a.touch("no-one")
	a.restart()
	a.poll("the second plug-in again", func() bool { return a.next()["two"] == "1" })
	if err := os.Remove(filepath.Join(a.dir, "no-one")); err != nil {
		t.Fatal(err)
	}
	a.poll("one function in both", func() bool { return a.next()["same"] == "--aa" })
}

// A library that was built after a patch has its own copy.
func TestCopiesArrive(t *testing.T) {
	t.Parallel()
	a := startCopies(t)
	a.patched(a.points("engine.cpp", "inline int copied = 5;", "&copied"), "engine_where()")
	a.points("two.cpp", "", "&copied")
	a.sh("sh", "-c", strings.Join([]string{"cd '" + a.dir + "'", env("CXX", "c++") + " -std=c++17 -g -O0 -fPIC -c two.cpp -o " + library("two") + ".dir/two.cpp.o",
		env("CXX", "c++") + " -shared -o " + library("two") + " " + library("two") + ".dir/two.cpp.o -L. -lengine"}, " && "))
	from := len(a.snapshot(&a.log))
	a.touch("two")
	a.waitLogFrom(from, library("engine")+" and "+library("two")+" each have a copied of their own, and a new build would have only one")
}

func TestCopiesOfClasses(t *testing.T) {
	t.Parallel()
	a := startCopies(t)
	a.rewrite("shared.h", "struct Any {};", "struct Any {};\nstruct Fresh { int code; };\nstruct Last final : Base { int n = 1; };")
	a.edit("engine.cpp", "return nullptr; }\n\nvoid", "static Last last; return &last; }\n\nvoid", "engine_fail() {}", "engine_fail() { throw Fresh{7}; }")
	a.edit("main.cpp", "return b ? 1 : 0;", "Last *l = dynamic_cast<Last *>(b);\n\treturn l ? 2 : b ? 1 : 0;",
		"} catch (...) {", "} catch (const Fresh &f) {\n\t\treturn f.code;\n\t} catch (...) {")
	a.want(a.next(), "kind", "2", "caught", "7")
}
