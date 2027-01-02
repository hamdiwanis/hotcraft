package session

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

func TestStoppedCompile(t *testing.T) {
	s, other := &Session{tmp: t.TempDir()}, t.TempDir()
	t.Setenv("TMPDIR", other)
	left := func(dir string) []string {
		names, _ := filepath.Glob(dir + "/*")
		return names
	}
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		for len(left(s.tmp))+len(left(other)) == 0 && ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		stop()
	}()
	s.exec(ctx, other, []string{"sh", "-c", "mktemp $TMPDIR/ccXXXXXX; exec sleep 60"})
	if n := left(other); len(n) > 0 {
		t.Errorf("a compiler that was stopped left %q", n)
	}
	if n := left(s.tmp); len(n) != 1 {
		t.Errorf("the session's folder has %q", n)
	}
}

// The source is saved while the normal compile reads it, and undone after it.
func TestPrecompileUndone(t *testing.T) {
	dir := t.TempDir()
	source, compiler, once := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "compiler"), filepath.Join(dir, "once")
	write := func(path, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	const text = "#include <cstddef>\nint f(int n) { return n + 1; }\n"
	write(source, text, 0o644)
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	write(compiler, `#!/bin/sh
case " $* " in
*" `+source+` "*) if [ ! -e `+once+` ]; then
	: > `+once+`
	cp `+source+` `+once+`.cpp
	sed 's/n + 1/n + 2/' `+once+`.cpp > `+source+`
	`+cxx+` "$@"
	code=$?
	sleep 0.05
	cat `+once+`.cpp > `+source+`
	exit $code
fi ;;
esac
exec `+cxx+` "$@"
`, 0o755)

	u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{compiler, "-O0", "-c", source, "-o", "a.o"}}}
	s := &Session{tmp: dir, units: []*unit{u}}
	s.startFaster(false)
	defer s.faster.wg.Wait()
	defer s.faster.stop()
	if done, why, err := s.precompile(u); !done || err != nil {
		t.Fatalf("not precompiled: %v, %s, %v", done, why, err)
	}
	if _, err := os.Stat(once); err != nil {
		t.Fatal("the source wasn't saved during the compile")
	}
	if p := s.faster.ready[u.key].pairs; len(p) > 0 {
		t.Errorf("another version of the source counts as the same: %v", p)
	}
}

func TestPrecompileAfterSave(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	source, said := filepath.Join(dir, "a.cpp"), make(chan string, 8)
	u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{cxx, "-O0", "-c", source, "-o", "a.o"}}}
	s := &Session{tmp: t.TempDir(), units: []*unit{u}, Notice: func(m string) { said <- m }}
	s.startFaster(false)
	defer s.faster.wg.Wait()
	defer s.faster.stop()
	for name, text := range map[string]string{"a.cpp": "#include \"a.h\"\nint f() { return N; }\n", "a.h": "#define N 1\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s.speedUp(u)
	select {
	case m := <-said:
		if !strings.Contains(m, "are faster now") {
			t.Error(m)
		}
	case <-time.After(time.Minute):
		t.Error("hcc says nothing")
	}
}

func TestFullNames(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "src"), 0o755)
	for _, f := range []string{"src/a.cpp", "src/b c.h"} {
		os.WriteFile(filepath.Join(dir, f), nil, 0o644)
	}
	got := full(`In file included from src/b c.h:2,
                 from src/a.cpp:1:
src/a.cpp: In function 'int f()':
src/a.cpp:3:4: error: no
    3 | src/a.cpp:3
gone.h:1:1: error: no
/usr/include/x.h:1:1: note: here
cc1plus: all warnings being treated as errors`, dir)
	want := strings.ReplaceAll(`In file included from @src/b c.h:2,
                 from @src/a.cpp:1:
@src/a.cpp: In function 'int f()':
@src/a.cpp:3:4: error: no
    3 | src/a.cpp:3
gone.h:1:1: error: no
/usr/include/x.h:1:1: note: here
cc1plus: all warnings being treated as errors`, "@", dir+"/")
	if got != want {
		t.Errorf("%s\nwant\n%s", got, want)
	}
}

// With -v, hcc says why a file has no faster compile.
func TestPrecompileSays(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	for _, c := range []struct {
		name, text, want string
		set              func(*compdb.Entry)
	}{
		{"mistake", "#include <cstddef>\nint f( { return 1; }\n", "take the normal compile for now: it doesn't compile now", func(*compdb.Entry) {}},
		{"changing", "#include \"a.h\"\nint f() { return 1; }\n", "take the normal compile for now: its files changed meanwhile", func(e *compdb.Entry) {
			e.Args[0] = filepath.Join(e.Dir, "compiler")
		}},
		{"modules", "import a;\n", "take the normal compile: it uses modules", func(e *compdb.Entry) { e.Modular = true }},
		{"own", "#include <cstddef>\n", "take the normal compile: the project precompiles its headers itself", func(e *compdb.Entry) { e.PCH = "all.h" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(dir, "a.cpp")
			for name, text := range map[string]string{source: c.text, filepath.Join(dir, "a.h"): "int g();\n",
				filepath.Join(dir, "compiler"): "#!/bin/sh\necho >> '" + dir + "/a.h'\nexec " + cxx + " \"$@\"\n"} {
				if err := os.WriteFile(name, []byte(text), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{cxx, "-O0", "-c", source, "-o", "a.o"}}}
			c.set(&u.Entry)
			said := make(chan string, 1)
			s := &Session{tmp: t.TempDir(), units: []*unit{u}, Notice: func(text string) { said <- text }}
			s.startFaster(false)
			defer s.faster.wg.Wait()
			defer s.faster.stop()
			s.speedUp(u)
			select {
			case text := <-said:
				if text != "saves of a.cpp "+c.want {
					t.Errorf("hcc said %q", text)
				}
			case <-time.After(20 * time.Second):
				t.Error("hcc said nothing")
			}
		})
	}
}
