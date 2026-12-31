package session

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/layout"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// project has sources that name headers in several ways.
func project(t *testing.T) (dir string, s *Session, write func(name, text string)) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var later time.Duration
	write = func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		time.Sleep(later)
	}
	write("src/deep/own.h", "#pragma once\n#include \"../next.h\"\nstruct Own { int a, b; };\n")
	write("src/next.h", "#pragma once\ninline int next(int x) { return x + 1; }\n")
	write("inc/lib/lib.h", "#pragma once\n#include \"../abs.h\"\ninline const char *where() { return __FILE__; }\n")
	write("inc/abs.h", "#pragma once\nstatic const double half = 0.5;\n")
	write("inc/pairs.h", "#pragma once\nstruct Pair { int a, b; };\ninline int (*pick(int n))(const Pair &) {\n\tif (n) return [](const Pair &p) { return p.a; };\n\treturn [](const Pair &p) { return p.b; };\n}\n")
	write("over/other.h", "")
	write("inc/named.h", "inline int named() { return 3; }\n")
	write("src/a.cpp", "#include <cstdio>\n#include \"deep/own.h\"\n#include <lib/lib.h>\n#include \""+dir+"/inc/abs.h\"\n#define NAMED \"named.h\"\n#include NAMED\n#include <pairs.h>\n#if __has_include(\"some.h\") || __has_include(<deep/some.h>)\nstruct Found { int n; } found;\n#endif\n"+
		"Own own{1, 2};\nint f(int x) { return next(x) + own.b + (int)half; }\nvoid g() { std::printf(\"%s %s %d\", where(), __FILE__, named()); }\nconst char *when() { return __TIMESTAMP__; }\nint p(const Pair &v) { return pick(0)(v) - pick(1)(v); }\nint h(int x) { return [x](int y) { return x + y; }(2); }\n"+
		"#ifdef PRE\nint pre() { return PRE; }\n#endif\n")
	write("inc/pre.h", "#pragma once\n#include \"abs.h\"\n#include \"../src/next.h\"\n#define PRE 1\n")
	later = 25 * time.Millisecond
	time.Sleep(later)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	u := &unit{Entry: compdb.Entry{Dir: dir + "/src", Source: dir + "/src/a.cpp", Args: []string{cxx, "-O0", "-I../over", "-I../inc", "-c", "a.cpp", "-o", "a.o"}}}
	tmp := filepath.Join(dir, "tmp")
	os.Mkdir(tmp, 0o700)
	return dir, &Session{tmp: tmp, units: []*unit{u}}, write
}

func (s *Session) learn(t *testing.T, change func()) (compiled, error) {
	t.Helper()
	b := newBasis()
	defer b.close()
	b.add(s.units)
	change()
	return s.compileFirst(context.Background(), b, s.units[0])
}

func alike(t *testing.T, file string, want, got compiled) {
	t.Helper()
	if n := layout.Changed(want.types, got.types); len(n) > 0 {
		t.Errorf("%s: other types: %v", file, n)
	}
	if !maps.EqualFunc(want.file.Defs, got.file.Defs, func(a, b *obj.Sym) bool { return want.file.Fingerprint(a.Atom) == got.file.Fingerprint(b.Atom) }) {
		t.Errorf("%s: other code", file)
	}
	if !maps.Equal(want.file.Places, got.file.Places) {
		t.Errorf("%s: functions at %v, want %v", file, got.file.Places, want.file.Places)
	}
	if !maps.Equal(want.file.Lambdas, got.file.Lambdas) {
		t.Errorf("%s: lambdas %v, want %v", file, got.file.Lambdas, want.file.Lambdas)
	}
	slices.Sort(want.deps)
	slices.Sort(got.deps)
	if !slices.Equal(want.deps, got.deps) {
		t.Errorf("%s: headers %v, want %v", file, got.deps, want.deps)
	}
	if !maps.Equal(want.made, got.made) {
		t.Errorf("%s: made from %v, want %v", file, got.made, want.made)
	}
}

// What is compiled in a replica is what the project had.
func TestReplica(t *testing.T) {
	t.Parallel()
	const one, two = "\tif (n) return [](const Pair &p) { return p.a; };\n", "\treturn [](const Pair &p) { return p.b; };\n"
	for _, pre := range []bool{false, true} {
		for _, c := range []struct{ file, was, is string }{
			{"src/a.cpp", "next(x)", "next(x +\n\n5)"},
			{"src/a.cpp", "return [x](int y) { return x + y; }(2);", "int more = [x](int y) { return x - y; }(2);\nreturn more + [x](int y) { return x + y; }(2);"},
			{"src/next.h", "x + 1", "x + 2"},
			{"inc/abs.h", "0.5", "1.5"},
			{"inc/lib/lib.h", "__FILE__", "\"here\""},
			{"inc/pairs.h", "int a, b;", "\nint b, a;\nint c;"},
			{"inc/pairs.h", one + two, "\tif (!n) return [](const Pair &p) { return p.b; };\n\treturn [](const Pair &p) { return p.a; };\n"},
			{"inc/pre.h", "PRE 1", "PRE 2"},
			{"src/some.h", "", "// new\n"},
			{"over/deep/some.h", "", "// new\n"},
			{"over/pairs.h", "", "// new\n"},
			{"over/named.h", "", "inline int named() { return 5; } // only the compiler knows of it\n"},
		} {
			name := fmt.Sprintf("%s: %q, precompiled %v", c.file, c.is, pre)
			// Its folder gets this name, and clang's -ffile-prefix-map can't take one with a =.
			t.Run(fmt.Sprint(c.file, " ", pre), func(t *testing.T) {
				t.Parallel()
				dir, s, write := project(t)
				if pre {
					s.units[0].PCH = filepath.Join(dir, "inc/pre.h")
				}
				want, err := s.learn(t, func() {})
				if err != nil {
					t.Fatal(err)
				}
				got, err := s.learn(t, func() {
					if c.was != "" {
						b, _ := os.ReadFile(filepath.Join(dir, c.file))
						if !strings.Contains(string(b), c.was) {
							t.Fatalf("%s has no %q", c.file, c.was)
						}
						write(c.file, strings.Replace(string(b), c.was, c.is, 1))
						return
					}
					write("aside", c.is)
					old, top := time.Now().Add(-time.Hour), filepath.Join(dir, strings.Split(c.file, "/")[0])
					fi, _ := os.Stat(top)
					os.Chtimes(filepath.Join(dir, "aside"), old, old)
					os.MkdirAll(filepath.Dir(filepath.Join(dir, c.file)), 0o755)
					os.Rename(filepath.Join(dir, "aside"), filepath.Join(dir, c.file))
					os.Chtimes(top, fi.ModTime(), fi.ModTime()) // as rsync does
				})
				if c.file == "over/named.h" {
					if err == nil {
						t.Errorf("%s: no doubt about it", name)
					}
					return
				}
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if alike(t, name, want, got); len(want.file.Lambdas) == 0 {
					t.Errorf("%s: no lambdas", name)
				}
				for _, h := range s.pchs.all {
					s.pchs.clean(h.now)
				}
				os.Remove(s.empty())
				s.lose(func(*result) bool { return true })
				left, _ := os.ReadDir(s.tmp)
				for end := time.Now().Add(20 * time.Second); len(left) > 0 && time.Now().Before(end); left, _ = os.ReadDir(s.tmp) {
					time.Sleep(10 * time.Millisecond) // the replica goes in the background
				}
				if len(left) > 0 {
					t.Errorf("%s: %v is left", name, left[0])
				}
			})
		}
	}
}

// Nobody has what the header was, so more compiles wouldn't help.
func TestLostHeader(t *testing.T) {
	t.Parallel()
	for _, also := range []bool{false, true} {
		_, s, write := project(t)
		b := newBasis()
		defer b.close()
		b.add(s.units)
		if write("inc/named.h", "inline int named() { return 4; }\n"); also {
			write("inc/pairs.h", "#include \"named.h\"\n")
		}
		_, err := s.compileFirst(t.Context(), b, s.units[0])
		if err == nil || !strings.Contains(err.Error(), " changed before hcc had compiled a.cpp") {
			t.Errorf("no doubt about it: %v", err)
		}
		if n := len(b.replicas); (n > 0) != also {
			t.Errorf("%d replicas, although a known header changed: %v", n, also)
		}
	}
}

// A saved header may name one that is new, but the program has neither.
func TestNewerHeaders(t *testing.T) {
	t.Parallel()
	_, s, write := project(t)
	c, err := s.learn(t, func() {
		write("inc/later.h", "")
		write("inc/abs.h", "#pragma once\n#include \"later.h\"\nstatic const double half = 1.5;\n")
	})
	if err != nil || slices.ContainsFunc(c.deps, func(f string) bool { return strings.HasSuffix(f, "/later.h") }) {
		t.Errorf("got %v, %v", c.deps, err)
	}
}

// A build may have taken a header that wasn't there before.
func TestReuse(t *testing.T) {
	t.Parallel()
	_, s, write := project(t)
	old, u := newBasis(), s.units[0]
	defer old.close()
	old.add(s.units)
	c, err := s.compileFirst(t.Context(), old, u)
	if err != nil {
		t.Fatal(err)
	}
	old.found[u] = c
	reused := func() bool {
		b := newBasis()
		defer b.close()
		b.add(s.units)
		b.reuse(old)
		return len(b.found) == 1
	}
	if !reused() {
		t.Error("the result is as good as before")
	}
	write("src/some.h", "")
	if reused() {
		t.Error("the result is from before some.h")
	}
}

// Many systems give a save the same time as one right before it.
func TestJustSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.c")
	b := newBasis()
	defer b.close()
	os.WriteFile(path, []byte("int a = 1;"), 0o644)
	if text := string(b.read(path)); text != "int a = 1;" || just(b.files[path].changed) {
		t.Errorf("read %q, but the next save could go unnoticed", text)
	}
	os.WriteFile(path, []byte("int a = 2;"), 0o644)
	if len(b.changed([]string{path})) != 1 {
		t.Error("the next save went unnoticed")
	}
}

func TestReplicaSanitizers(t *testing.T) {
	t.Parallel()
	for i, name := range []string{"address", "undefined", "undefined", "thread"} { // clang's names of types have the path, and are aligned
		dir, s, write := project(t)
		s.tmp += strings.Repeat("x", i)
		os.MkdirAll(s.tmp, 0o700)
		s.units[0].Args = append(s.units[0].Args, "-fsanitize="+name)
		want, err := s.learn(t, func() {})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, "src/next.h"))
		got, err := s.learn(t, func() { write("src/next.h", strings.Replace(string(b), "x + 1", "x + 2", 1)) })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		alike(t, name, want, got)
		for n, a := range want.file.Defs {
			if b := got.file.Defs[n]; b != nil && want.file.Fingerprint(a.Atom) != got.file.Fingerprint(b.Atom) {
				t.Errorf("%s: other code in %s", name, n)
			}
		}
	}
}

func TestReplicaModules(t *testing.T) {
	t.Parallel()
	for file, change := range map[string][2]string{
		"main.cpp":  {"two()", "two() + 1"},
		"calc.cppm": {"+ step", "+ 5 * step"},
		"base.cppm": {"return step", "return 3 * step"},
		"base.h":    {"STEP 1", "STEP 2"},
	} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			dir, s, write := project(t)
			write("base.h", "#define STEP 1\n")
			write("base.cppm", "module;\n#include \"base.h\"\nexport module base;\nexport inline constexpr int step = STEP;\nexport inline int one() { return step; }\n")
			write("calc.cppm", "export module calc;\nimport base;\nexport inline int two() { return one() + step; }\n")
			write("main.cpp", "import calc;\nint f() { return two(); }\n")
			cxx := s.units[0].Compiler()[0]
			options := []string{cxx, "-std=c++20", "-O0"}
			if v, _ := exec.Command(cxx, "--version").Output(); strings.Contains(string(v), "clang") {
				options = append(options, "-fprebuilt-module-path=.")
				if strings.HasPrefix(string(v), "Apple") {
					options = append(options, "-fcxx-modules")
				}
			} else {
				options = append(options, "-fmodules-ts", "-x", "c++")
			}
			var entries []compdb.Entry
			for _, f := range []string{"base.cppm", "calc.cppm", "main.cpp"} {
				entries = append(entries, compdb.Entry{Dir: dir, Source: filepath.Join(dir, f), Args: append(slices.Clone(options), "-c", f)})
			}
			compdb.Resolve(entries, nil)
			s.units[0].Entry = entries[2]
			want, err := s.learn(t, func() {})
			if err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(filepath.Join(dir, file))
			got, err := s.learn(t, func() { write(file, strings.Replace(string(b), change[0], change[1], 1)) })
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			alike(t, file, want, got)
			if len(got.deps) < 3 {
				t.Errorf("%s: made from %v", file, got.deps)
			}
		})
	}
}

// A header that is reached through a link includes one with "..", which is where
// the link leads to, and not beside the link.
func TestReplicaLinks(t *testing.T) {
	t.Parallel()
	dir, s, write := project(t)
	write("inc/step.h", "enum { STEP = 1 };\n")
	write("src/step.h", "enum { STEP = 7 };\n")
	write("inc/lib/lib.h", "#pragma once\n#include \"../step.h\"\n")
	write("src/a.cpp", "#include \"way/lib.h\"\nint f() { return STEP; }\n")
	s.tmp = dir + "/temporary"
	for name, to := range map[string]string{"/src/way": "../inc/lib", "/temporary": "tmp"} {
		if err := os.Symlink(to, dir+name); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"inc/step.h", "inc/lib/lib.h"} {
		want, err := s.learn(t, func() {})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(dir, file))
		text := string(b) + "enum { MORE };\n"
		got, err := s.learn(t, func() { write(file, text) })
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		alike(t, file, want, got)
		if now, _ := os.ReadFile(filepath.Join(dir, file)); string(now) != text {
			t.Errorf("%s is %q now", file, now)
		}
		write(file, string(b))
	}
}

// clang takes the first = in -ffile-prefix-map for the end of the folder.
func TestReplicaEquals(t *testing.T) {
	t.Parallel()
	dir, s, write := project(t)
	s.tmp = filepath.Join(s.tmp, "t=u")
	os.Mkdir(s.tmp, 0o700)
	want, err := s.learn(t, func() {})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "src/a.cpp"))
	got, err := s.learn(t, func() {
		write("src/a.cpp", strings.Replace(string(b), "return [x]", "int more = [x](int y) { return x - y; }(2);\nreturn more + [x]", 1))
	})
	if clang, _ := s.isClang(t.Context(), &s.units[0].Entry); clang {
		if err == nil || !strings.Contains(err.Error(), "changed before hcc had compiled a.cpp") {
			t.Errorf("got %v", err)
		}
	} else if err != nil {
		t.Error(err)
	} else {
		alike(t, "src/a.cpp", want, got)
	}
}

// The change is in a file that only the compiler knows.
func TestReplicaUnsure(t *testing.T) {
	t.Parallel()
	for _, together := range []bool{false, true} {
		t.Run(fmt.Sprint(together), func(t *testing.T) {
			t.Parallel()
			_, s, write := project(t)
			c, err := s.learn(t, func() {
				write("inc/pairs.h", "#pragma once\nstruct Pair { int a, b; };\ninline int (*pick(int n))(const Pair &) {\n\tif (n) return [](const Pair &p) { return p.a; };\n\treturn [](const Pair &p) { return p.b; };\n}\n")
				write("over/other.h", "")
				write("inc/named.h", "inline int named() { return 4; }\n")
				if together {
					write("src/next.h", "#pragma once\ninline int next(int x) { return x + 2; }\n")
				}
			})
			if err == nil || !strings.Contains(err.Error(), "changed before hcc had compiled a.cpp") {
				t.Errorf("%v, from %v", err, c.deps)
			}
		})
	}
}

// Each compile sees another header change, or miss for a moment, as when a
// branch is checked out.
func TestReplicaManySaves(t *testing.T) {
	t.Parallel()
	for name, then := range map[string]string{
		"changed": "",
		"away":    "[ $n = 1 ] || { mv $h $h~; (sleep 0.3; mv $h~ $h) & sleep 0.1; }",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			write(t, filepath.Join(dir, "cc"), "#!/bin/sh\nfor f; do case $f in *a.c)\n\tcd "+dir+"\n\techo >> n; n=$(($(wc -l < n))); h=h$n.h\n\t"+
				cmp.Or(then, ":")+"\n\t[ ! -e $h ] || echo '#define H 2' > $h\n\tcd - > /dev/null;;\nesac; done\nexec "+cmp.Or(os.Getenv("CC"), "cc")+" \"$@\"\n")
			os.Chmod(filepath.Join(dir, "cc"), 0o755)
			text := ""
			for i := range 8 {
				h := fmt.Sprintf("h%d.h", i+1)
				write(t, filepath.Join(dir, h), fmt.Sprintf("static int h%d = 1;\n", i+1))
				text += "#include \"" + h + "\"\n"
			}
			write(t, filepath.Join(dir, "a.c"), text+"int a(void) { return h1 + h2 + h3 + h4 + h5 + h6 + h7 + h8; }\n")
			time.Sleep(2 * coarse)
			s := &Session{tmp: t.TempDir(), basis: newBasis()}
			s.Until(context.Background())
			t.Cleanup(s.basis.close)
			u := &unit{Entry: compdb.Entry{Dir: dir, Source: filepath.Join(dir, "a.c"), Args: []string{filepath.Join(dir, "cc"), "-g", "-c", "a.c"}}}
			s.units = []*unit{u}
			s.basis.add(s.units)
			c, err := s.compileFirst(t.Context(), s.basis, u)
			if err != nil {
				t.Fatal(err)
			}
			if c.file == nil || c.file.Defs[symbol("a")] == nil {
				t.Error("no code")
			}
		})
	}
}

// The compiler takes another header of the same name, and doesn't say so.
func TestReplicaDeletedHeader(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "cc"), "#!/bin/sh\ncase $* in *a.c*) rm -f "+dir+"/h.h;; esac\nexec "+cmp.Or(os.Getenv("CC"), "cc")+" \"$@\"\n")
	os.Chmod(filepath.Join(dir, "cc"), 0o755)
	os.Mkdir(filepath.Join(dir, "inc"), 0o755)
	write(t, filepath.Join(dir, "inc/h.h"), "int other(void) { return 1; }\n")
	write(t, filepath.Join(dir, "h.h"), "int first(void) { return 1; }\n")
	write(t, filepath.Join(dir, "a.c"), "#include \"h.h\"\n")
	time.Sleep(2 * coarse)
	s := &Session{tmp: t.TempDir(), basis: newBasis()}
	s.Until(context.Background())
	t.Cleanup(s.basis.close)
	u := &unit{Entry: compdb.Entry{Dir: dir, Source: filepath.Join(dir, "a.c"), Args: []string{filepath.Join(dir, "cc"), "-g", "-Iinc", "-c", "a.c"}}}
	s.units = []*unit{u}
	s.basis.add(s.units)
	c, err := s.compileFirst(t.Context(), s.basis, u)
	if err != nil {
		t.Fatal(err)
	}
	if c.file.Defs[symbol("first")] == nil || !slices.Contains(c.deps, filepath.Join(dir, "h.h")) {
		t.Errorf("compiled with %q", c.deps)
	}
}

// The project is in a folder that is full of other things, such as /tmp.
func TestReplicaInFullFolder(t *testing.T) {
	t.Parallel()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 * crowd {
		write(t, filepath.Join(top, fmt.Sprintf("%d.h", i)), "enum { OTHER = 1 };\n")
	}
	dir := filepath.Join(top, "project")
	for _, d := range []string{"src", "inc"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	source := filepath.Join(dir, "src/a.c")
	write(t, source, "#include \"h.h\"\n#define NAME(n) TOP/n.h\n#define TEXT(n) #n\n#define PATH(n) TEXT(n)\n#include PATH(NAME(7))\nint a = OTHER;\n")
	write(t, filepath.Join(dir, "inc/h.h"), "")
	u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{"cc", "-I" + dir + "/inc", "-DTOP=" + top, "-c", "src/a.c"}}}
	b := newBasis()
	defer b.close()
	b.add([]*unit{u})
	m, err := b.reflect(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := os.ReadDir(m.root + top); err != nil || len(list) != 1 {
		t.Errorf("%d in the folder above, %v", len(list), err)
	}
	for path, in := range map[string]bool{source: true, filepath.Join(dir, "inc/h.h"): true, filepath.Join(dir, "new.h"): true, filepath.Join(top, "7.h"): false} {
		if got := m.path(path); (got != path) != in || missing(got) && filepath.Base(path) != "new.h" {
			t.Errorf("%s is %s", path, got)
		}
	}
	if out, err := exec.Command("cc", "-I"+m.path(dir+"/inc"), "-DTOP="+top, "-c", m.path(source), "-o", os.DevNull).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// Ending the first compiles doesn't wait until the replica is gone: hcc would
// see nothing that happens until then.
func TestReplicaOfFullFolder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for i := range 5000 {
		write(t, filepath.Join(dir, fmt.Sprintf("%d.h", i)), "")
	}
	source := filepath.Join(dir, "a.c")
	write(t, source, "int a;\n")
	b := newBasis()
	b.add([]*unit{{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{"cc", "-c", "a.c"}}}})
	t0 := time.Now()
	m, err := b.reflect(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	made := time.Since(t0)
	t0 = time.Now()
	b.close()
	if took := time.Since(t0); took > made/10 {
		t.Errorf("it took %v to end, and %v to make the replica", took, made)
	}
	for end := time.Now().Add(time.Minute); !missing(filepath.Dir(m.root)); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the replica is still there")
		}
	}
}
