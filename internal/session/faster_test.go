package session

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type racer struct {
	*Session
	t   *testing.T
	dir string
	u   *unit
}

// race prepares the faster compile of src/a.c or src/a.cpp. Files that start with a / are outside the project.
func race(t *testing.T, files map[string]string, args ...string) *racer {
	t.Helper()
	dir := t.TempDir()
	tmp, name, cc := filepath.Join(dir, "tmp"), "a.c", cmp.Or(os.Getenv("CC"), "cc")
	if files["src/a.c"] == "" {
		name, cc = "a.cpp", cmp.Or(os.Getenv("CXX"), "c++")
	}
	os.Mkdir(tmp, 0o755)
	q := &racer{t: t, dir: dir}
	for f, text := range files {
		q.write(f, text)
	}
	q.u = &unit{Entry: compdb.Entry{Dir: filepath.Join(dir, "p"), Source: filepath.Join(dir, "p/src", name), Args: append(append([]string{cc, "-O0"}, args...), "-c", "src/"+name, "-o", "a.o")}}
	q.Session = &Session{tmp: tmp, units: []*unit{q.u}}
	q.startFaster(false)
	t.Cleanup(func() {
		q.faster.stop()
		q.faster.wg.Wait()
	})
	return q
}

func (q *racer) write(name, text string) {
	q.t.Helper()
	path := filepath.Join(q.dir, "p", name)
	if name[0] == '/' {
		path = filepath.Join(q.dir, name)
	}
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		q.t.Fatal(err)
	}
}

func (q *racer) prepare() (why string) {
	q.t.Helper()
	time.Sleep(60 * time.Millisecond) // what is newer counts as changing
	if f := q.faster.ready[q.u.key]; f != nil {
		q.forget(q.u, f)
	}
	done, why, err := q.precompile(q.u)
	if err != nil {
		why = err.Error()
	}
	if done != (why == "") {
		q.t.Fatalf("done is %v: %q", done, why)
	}
	return why
}

// has compiles the source and checks whether that was the fast way, and that the code has a number.
func (q *racer) has(fast bool, n int) {
	q.t.Helper()
	c, err := q.compileAny(q.t.Context(), q.u, "")
	if err != nil {
		q.t.Fatal(err)
	}
	if c.fast != fast {
		q.t.Errorf("fast is %v, want %v (answer %d)", c.fast, fast, n)
	}
	d := c.file.Defs["answer"]
	if d == nil {
		d = c.file.Defs["_answer"]
	}
	if d == nil || len(d.Atom.Data) < 4 || int(d.Atom.Data[0]) != n {
		q.t.Errorf("answer isn't %d: %v", n, d.Atom)
	}
}

// The faster compile is only for what gives the same as the normal one.
func TestFasterRefuses(t *testing.T) {
	const answer = "int answer = ANSWER;\n"
	for name, c := range map[string]struct {
		files map[string]string
		args  string
		want  string
	}{
		"another header": {map[string]string{"src/a.c": "#include \"lib/api.h\"\nint x;\n", "src/config.h": "#define ANSWER 1\n", "include/config.h": "#define ANSWER 100\n", "include/lib/api.h": "#include \"config.h\"\n"},
			"-Iinclude", "with precompiled headers, api.h could include another config.h"},
		"looks for a header": {map[string]string{"src/a.c": "#include <lib/api.h>\nint x;\n", "src/config.h": "", "include/lib/api.h": "#if __has_include(\"config.h\")\n#define ANSWER 1\n#else\n#define ANSWER 2\n#endif\n"},
			"-Iinclude", "with precompiled headers, api.h could include another config.h"},
		"the same header": {map[string]string{"src/a.c": "#include <lib/api.h>\n" + answer, "src/config.h": "#define ANSWER 7\n", "include/lib/api.h": "#include \"config.h\"\n"},
			"-Iinclude -Isrc", ""},
		"named by a macro": {map[string]string{"src/a.c": "#include <lib/api.h>\nint x;\n", "src/config.h": "#define ANSWER 1\n", "include/config.h": "#define ANSWER 100\n", "include/lib/api.h": "#define CONFIG \"config.h\"\n#include CONFIG\n"},
			"-Iinclude", "only one way of compiling it reads DIR/include/config.h"},
		"pack in a header":  {map[string]string{"src/a.c": "#include \"on.h\"\nint x;\n", "src/on.h": "#pragma pack(push, 1)\n"}, "", "#pragma pack(push, 1) goes on after its headers"},
		"pack and unpack":   {map[string]string{"src/a.c": "#include \"on.h\"\n#include \"off.h\"\nint x;\n", "src/on.h": "#pragma pack(push, 1)\n", "src/off.h": "#pragma pack(pop)\n"}, "", ""},
		"base file":         {map[string]string{"src/a.c": "#include \"a.h\"\nconst char *x = __BASE_FILE__;\n", "src/a.h": "\n"}, "", "a.c has __BASE_FILE__"},
		"base file, header": {map[string]string{"src/a.c": "#include \"a.h\"\nint x;\n", "src/a.h": "#define HERE __BASE_FILE__\n"}, "", "a.h has __BASE_FILE__"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := race(t, c.files, strings.Fields(c.args)...)
			if got := q.prepare(); got != strings.ReplaceAll(c.want, "DIR", filepath.Join(q.dir, "p")) {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}

// A save may change what is after the headers. That can still make the faster
// compile wrong.
func TestFasterLater(t *testing.T) {
	const top, late = "#include \"a.h\"\n", "int x;\n#include <lib/late.h>\nconst int answer = ANSWER;\n"
	q := race(t, map[string]string{"src/a.c": top, "src/a.h": "\n", "src/config.h": "#define ANSWER 2\n", "include/config.h": "#define ANSWER 3\n"}, "-Iinclude")
	for _, c := range []struct {
		text, late string
		fast       bool
		n          int
	}{
		{late, "#define ANSWER 4\n", true, 4},
		{late, "#include <config.h>\n", true, 3},
		{late, "#include \"config.h\"\n", false, 3},
		{late, "#define CONFIG \"config.h\"\n#include CONFIG\n", false, 3},
		{"#pragma pack(1)\nstruct s { char c; int i; };\n" + late, "#define ANSWER sizeof(struct s)\n", true, 5},
		{late + "const char *y = __BASE_FILE__;\n", "#define ANSWER 6\n", false, 6},
	} {
		q.write("src/a.c", top+late)
		q.write("include/lib/late.h", "#define ANSWER 1\n")
		if why := q.prepare(); why != "" {
			t.Fatal(why)
		}
		q.write("src/a.c", top+c.text)
		q.write("include/lib/late.h", c.late)
		q.has(c.fast, c.n)
	}
}

// The system's headers may change too.
func TestFasterSystem(t *testing.T) {
	q := race(t, map[string]string{"src/a.c": "#include <lib.h>\nconst int answer = ANSWER;\n", "/ext/lib.h": "#define ANSWER 1\n"}, "-isystem", "../ext")
	if why := q.prepare(); why != "" {
		t.Fatal(why)
	}
	q.has(true, 1)
	q.write("/ext/lib.h", "#define ANSWER 2\n")
	q.has(false, 2)
	if why := q.prepare(); why != "" {
		t.Fatal(why)
	}
	q.has(true, 2)
}

func TestFasterPragma(t *testing.T) {
	q := race(t, map[string]string{"src/a.c": "#include \"a.h\"\n#pragma pack(push, 1)\n#include \"b.h\"\nconst int answer = 1;\n#pragma pack(pop)\n", "src/a.h": "\n", "src/b.h": "\n"})
	if why := q.prepare(); why != "" {
		t.Fatal(why)
	}
	q.write("src/a.c", "#include \"a.h\"\n#pragma pack(push, 1)\n#include \"b.h\"\nstruct s { char c; int i; };\nconst int answer = sizeof(struct s);\n#pragma pack(pop)\n")
	q.has(true, 5)
}

// Nothing but a constant differs, which is why both ways are compared.
func TestFasterConstant(t *testing.T) {
	q := race(t, map[string]string{"src/a.c": "#include \"a.h\"\nint f(void) { return 1; }\n", "src/a.h": "\n"})
	cc := q.u.Args[0]
	clang, err := q.isClang(t.Context(), &q.u.Entry)
	if err != nil {
		t.Fatal(err)
	}
	q.write("cc", "#!/bin/sh\nfor a; do case $a in "+q.tmp+"/*/a.c) sed -i.old 's/return 1;/return 2;/' $a;; esac; done\nexec "+cc+" \"$@\"\n")
	q.u.Args[0] = filepath.Join(q.dir, "p/cc")
	os.Chmod(q.u.Args[0], 0o755)
	want := "f differs"
	if clang {
		want = "the preprocessed text differs"
	}
	if got := q.prepare(); got != "precompiled headers change the result: "+want {
		t.Errorf("%q, want %q", got, want)
	}
}

// Being careful must not cost it: all sources here that start with headers have it.
func TestFasterKept(t *testing.T) {
	for _, name := range []string{"app", "closures", "libs"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, err := filepath.Abs("../../e2e/testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			sources, _ := filepath.Glob(dir + "/*.c*")
			s := &Session{tmp: t.TempDir()}
			s.startFaster(false)
			defer s.faster.wg.Wait()
			defer s.faster.stop()
			n := 0
			for _, source := range sources {
				b, _ := os.ReadFile(source)
				if compdb.Preamble(string(b)) == "" {
					continue
				}
				cc := cmp.Or(os.Getenv("CXX"), "c++")
				if filepath.Ext(source) == ".c" {
					cc = cmp.Or(os.Getenv("CC"), "cc")
				}
				u := &unit{Entry: compdb.Entry{Dir: dir, Source: source, Args: []string{cc, "-O0", "-c", source, "-o", "a.o"}}, key: source}
				if done, why, err := s.precompile(u); !done {
					t.Errorf("%s: %s %v", filepath.Base(source), why, err)
				}
				n++
			}
			if n == 0 {
				t.Error("no sources")
			}
		})
	}
}

func TestOnlyOne(t *testing.T) {
	const sdk = "/SDKs/MacOSX.sdk/SDKSettings.json"
	for _, c := range []struct {
		a, b []string
		want string
	}{
		{[]string{"a.c", sdk}, []string{"a.c"}, ""},
		{[]string{"a.c"}, []string{sdk, "a.c"}, ""},
		{[]string{"a.c", sdk}, []string{"a.c", "a.h"}, "a.h"},
		{[]string{"a.c", "a.h"}, []string{"a.c", sdk}, "a.h"},
	} {
		if got := onlyOne(c.a, c.b); got != c.want {
			t.Errorf("%q and %q: got %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
