package session

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
)

type trial struct {
	*testing.T
	*Session
	u    *unit
	dir  string
	runs int
	last compiled
}

func newTrial(t *testing.T, args ...string) *trial {
	dir := t.TempDir()
	p := &trial{T: t, Session: &Session{tmp: t.TempDir()}, dir: dir}
	p.Until(t.Context())
	cc := filepath.Join(dir, "cc")
	p.write("cc", "#!/bin/sh\necho >> "+dir+"/runs\nexec "+cmp.Or(os.Getenv("CXX"), "c++")+" \"$@\"\n")
	os.Chmod(cc, 0o755)
	p.u = &unit{Entry: compdb.Entry{Dir: dir, Source: filepath.Join(dir, "a.cpp"), Args: append(append([]string{cc}, args...), "-c", "a.cpp")}}
	return p
}

func (p *trial) write(name, text string) {
	p.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(p.dir, name)), 0o755)
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(text), 0o644); err != nil {
		p.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond) // a header that is new must be older than the compile
}

// compiles checks whether the compiler runs, and what value() is then.
func (p *trial) compiles(want bool, value int) time.Duration {
	p.Helper()
	began := time.Now()
	c, err := p.compileOne(p.u)
	took := time.Since(began)
	if err != nil {
		p.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(p.dir, "runs"))
	ran := len(b) > p.runs
	p.runs = len(b)
	if ran != want || c.again == want {
		p.Fatalf("the compiler ran: %v, from before: %v", ran, c.again)
	}
	if c.file == p.last.file {
		p.Error("the same object again, which may have been changed since")
	}
	p.last = c
	if !p.u.current() {
		p.Error("the result isn't current")
	}
	d := c.file.Defs["_Z5valuev"]
	if d == nil {
		d = c.file.Defs["__Z5valuev"]
	}
	p.write("want.cpp", fmt.Sprintf("int value() { return %d; }\n", value))
	w := &unit{Entry: compdb.Entry{Dir: p.dir, Source: filepath.Join(p.dir, "want.cpp"), Args: slices.Clone(p.u.Args)}}
	w.Args[slices.Index(w.Args, "a.cpp")] = "want.cpp"
	is, err := p.compileWith(p.Context(), w, nil, "", "")
	if err != nil {
		p.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(p.dir, "runs"))
	p.runs = len(b)
	if got, want := c.file.Fingerprint(d.Atom), is.file.Fingerprint(is.file.Defs[d.Name].Atom); got != want {
		p.Errorf("value() isn't %d", value)
	}
	return took
}

func (p *trial) kept() int {
	os.Remove(p.empty())
	n, _ := filepath.Glob(filepath.Join(p.tmp, "*"))
	return len(n)
}

func TestRecent(t *testing.T) {
	t.Parallel()
	p := newTrial(t, "-Ifirst", "-Isecond")
	source := func(n int) string {
		return fmt.Sprintf("#include <vector>\n#include <map>\n#include <string>\n#include <iostream>\n#include \"n.h\"\nint value() { return N + %d; }\nstd::map<std::string, std::vector<int>> all; void add() { all[\"a\"].push_back(N); std::cout << N; }\n", n)
	}
	p.write("second/n.h", "#define N 10\n")
	p.write("a.cpp", source(1))
	first := p.compiles(true, 11)
	p.write("a.cpp", source(2))
	p.compiles(true, 12)
	p.write("a.cpp", source(1))
	t.Logf("a compile takes %v, and the same text later %v", first, p.compiles(false, 11))

	header := filepath.Join(p.dir, "second/n.h")
	fi, _ := os.Stat(header)
	p.write("second/n.h", "#define N 20\n")
	os.Chtimes(header, fi.ModTime(), fi.ModTime())
	p.compiles(true, 21)
	p.write("second/n.h", "#define N 10\n")
	p.compiles(false, 11)

	p.write("first/n.h", "#define N 30\n")
	p.compiles(true, 31)
	os.RemoveAll(filepath.Join(p.dir, "first"))
	p.compiles(false, 11)
	p.write("n.h", "#define N 40\n")
	p.compiles(true, 41)
	os.Remove(filepath.Join(p.dir, "n.h"))
	p.compiles(false, 11)

	p.write("cc", "#!/bin/sh\necho >> "+p.dir+"/runs\nexec "+cmp.Or(os.Getenv("CXX"), "c++")+" -DOTHER \"$@\"\n")
	p.compiles(true, 11)
	p.u.Args = append(p.u.Args, "-DMORE")
	p.compiles(true, 11)
	p.drop(p.u)
	if n := p.kept(); n > 0 {
		t.Errorf("%d files of a source that is gone", n)
	}
}

func TestRecentLooks(t *testing.T) {
	t.Parallel()
	p := newTrial(t, "-I.", "-Isub")
	p.write("a.cpp", "#if __has_include(<opt.h>)\n#include <opt.h>\n#else\n#define N 1\n#endif\nint value() { return N; }\n")
	p.compiles(true, 1)
	p.write("opt.h", "#define N 2\n")
	p.compiles(true, 2)
	os.Remove(filepath.Join(p.dir, "opt.h"))
	p.compiles(false, 1)

	os.Mkdir(filepath.Join(p.dir, "sub"), 0o700)
	p.write("sub/n.h", "#define N 3\n")
	const plain, macro = "int value() { return 4; }\n", "#define H \"n.h\"\n#include H\nint value() { return N; }\n"
	p.write("a.cpp", plain)
	p.compiles(true, 4)
	p.write("a.cpp", macro)
	p.compiles(true, 3)
	p.write("a.cpp", plain)
	p.compiles(false, 4)
	p.write("a.cpp", macro)
	p.compiles(false, 3)
	p.write("n.h", "#define N 5\n") // H is this one now
	p.compiles(true, 5)
	os.Remove(filepath.Join(p.dir, "n.h"))
	p.compiles(false, 3)

	const asks = "#define H \"m.h\"\n#if __has_include(H)\nint value() { return 6; }\n#else\nint value() { return 7; }\n#endif\n"
	p.write("a.cpp", asks)
	p.compiles(true, 7)
	p.write("a.cpp", plain)
	p.compiles(false, 4)
	p.write("a.cpp", asks)
	p.compiles(true, 7)
	p.write("m.h", "")
	p.compiles(true, 6)
}

// Debuggers read the object file of the code that runs now.
// The compiler hasn't seen a header that appears while it runs.
func TestRecentMeanwhile(t *testing.T) {
	t.Parallel()
	p := newTrial(t, "-I.")
	p.write("a.cpp", "#if __has_include(<opt.h>)\n#include <opt.h>\n#else\n#define N 1\n#endif\nint value() { return N; }\n")
	p.write("new.h", "#define N 2\n")
	p.write("cc", "#!/bin/sh\necho >> "+p.dir+"/runs\n"+cmp.Or(os.Getenv("CXX"), "c++")+" \"$@\"\ncase \"$*\" in --version|*-dM*) ;; *) mv -f new.h opt.h 2>/dev/null; esac; true\n")
	p.compiles(true, 1)
	p.compiles(true, 2)
	p.compiles(false, 2)
}

func TestRecentDebug(t *testing.T) {
	t.Parallel()
	p := newTrial(t, "-g", "-O2")
	p.u.keep = filepath.Join(t.TempDir(), "keep.o")
	var live part
	var before []byte
	for i, c := range []struct {
		value int
		again bool
	}{{1, false}, {2, false}, {1, true}, {3, false}, {1, true}, {2, true}} {
		p.write("a.cpp", fmt.Sprintf("int seen; int value() { return %d; }\n", c.value))
		p.compiles(!c.again, c.value)
		f := p.last.file
		if f.Path != p.u.keep {
			t.Fatalf("%d: the object is at %s", i, f.Path)
		}
		if p.last.debug == nil || p.last.debug.b != nil || p.last.object != nil {
			t.Errorf("%d: the whole object file stays in memory", i)
		}
		if i > 0 && (len(before) == 0 || !bytes.Equal(live.debug.read(), before)) {
			t.Errorf("%d: the object file of the code that runs is gone after the next compile", i)
		}
		live.debug = p.last.debug
		before = p.last.debug.read()
		if d, err := f.Sections(); err != nil || len(d) == 0 {
			t.Errorf("%d: %d debug sections, %v", i, len(d), err)
		}
		if f.Keep(p.last.debug.read()); len(p.last.debug.read()) == 0 {
			t.Errorf("%d: loops can't go on without the debug information", i)
		} else if _, err := f.Debug(); err != nil {
			t.Errorf("%d: %v", i, err)
		}
		if len(f.Vars) == 0 {
			t.Errorf("%d: it wasn't read as optimised code", i)
		}
	}
	p.u.keep = ""
	p.write("a.cpp", "int seen; int value() { return 1; }\n")
	if p.compiles(false, 1); p.last.file.Sections != nil {
		t.Error("nothing keeps the object file for debuggers")
	}
}

// Lambdas and new globals are matched with what the compile said about them.
func TestRecentFacts(t *testing.T) {
	t.Parallel()
	p := newTrial(t, "-g")
	source := func(n int) string {
		return fmt.Sprintf("extern \"C\" int getpid();\n__attribute__((const)) int fixed();\nstruct Set { int v; Set(int n) : v(n + getpid()) {} };\nstatic Set one(1), two(2);\nint value() { return %d; }\n__attribute__((always_inline)) inline int copied() { return one.v; }\nint lambda() { return [](int n) { return n + one.v + two.v; }(copied()); }\n", n)
	}
	var first compiled
	for i, again := range []bool{false, false, true} {
		p.write("a.cpp", source(i%2))
		p.compiles(!again, i%2)
		if !p.last.file.Declared.Fixed()["fixed"] {
			t.Errorf("%d: what it declares is unknown", i)
		}
		if c := p.last; len(c.file.Lambdas) != 1 || len(c.file.Places) < 3 || len(c.file.Inlined) != 1 {
			t.Fatalf("%d: %d lambdas, %d places, copies in %d functions", i, len(c.file.Lambdas), len(c.file.Places), len(c.file.Inlined))
		}
		if i == 0 {
			first = p.last
		}
	}
	if c := p.last; !reflect.DeepEqual(c.file.Lambdas, first.file.Lambdas) || !reflect.DeepEqual(c.file.Places, first.file.Places) || !reflect.DeepEqual(c.file.Inlined, first.file.Inlined) ||
		!reflect.DeepEqual(c.globals, first.globals) || !reflect.DeepEqual(c.types, first.types) {
		t.Errorf("%+v\n%+v", c, first)
	}
}

func TestRecentPCH(t *testing.T) {
	t.Parallel()
	p := newTrial(t)
	p.write("all.h", "#include \"deep.h\"\n")
	p.write("deep.h", "#define VALUE 1\n")
	p.write("a.cpp", "int value() { return VALUE; }\n")
	p.u.PCH = filepath.Join(p.dir, "all.h")
	p.compiles(true, 1)
	p.write("deep.h", "#define VALUE 2\n")
	p.compiles(true, 2)
	p.write("deep.h", "#define VALUE 1\n")
	p.compiles(false, 1)
	p.write("all.h", "#include \"deep.h\"\n#undef VALUE\n#define VALUE 3\n")
	p.compiles(true, 3)
	p.write("all.h", "#include \"deep.h\"\n")
	p.compiles(false, 1)
}

// The project's precompiled header may have one from a folder of the system.
func TestSystemPCH(t *testing.T) {
	t.Parallel()
	ext := t.TempDir()
	set := func(n string) {
		if err := os.WriteFile(filepath.Join(ext, "lib.h"), []byte("#define VALUE "+n+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set("1")
	p := newTrial(t, "-isystem", ext)
	p.write("all.h", "#include <lib.h>\n")
	p.write("a.cpp", "int value() { return VALUE; }\n")
	p.u.PCH = filepath.Join(p.dir, "all.h")
	p.compiles(true, 1)
	set("2")
	p.write("a.cpp", "int value() { return 0 + VALUE; }\n")
	p.compiles(true, 2)
}

func TestRecentLimit(t *testing.T) {
	t.Parallel()
	p := newTrial(t)
	for n := range maxRecent + 3 {
		p.write("a.cpp", fmt.Sprintf("int value() { return %d; }\n", n))
		p.compiles(true, n)
	}
	if n := p.kept(); n != maxRecent {
		t.Errorf("%d results are kept, want %d", n, maxRecent)
	}
	p.write("a.cpp", "int value() { return 5; }\n")
	p.compiles(false, 5)
	p.write("a.cpp", "int value() { return 1; }\n")
	p.compiles(true, 1)

	last := p.recent.all[maxRecent-1]
	last.size = maxRecentSize - last.size/2
	p.write("a.cpp", "int value() { return 6; }\n")
	p.compiles(false, 6)
	p.write("a.cpp", "int value() { return 100; }\n")
	p.compiles(true, 100)
	if _, err := os.Stat(last.object); err == nil {
		t.Error("more is kept than may be")
	}
	for _, r := range p.recent.all {
		if _, err := os.Stat(r.object); err != nil {
			t.Error(err)
		}
	}
	p.write("a.cpp", "int value() { return 1; }\n")
	p.compiles(true, 1)
}

// The first results come from the background, and undoing the first save needs one.
func TestRecentFirst(t *testing.T) {
	t.Parallel()
	for _, saved := range []bool{false, true} {
		p := newTrial(t)
		p.units = []*unit{p.u}
		p.write("a.cpp", "int value() { return 1; }\n")
		b := newBasis()
		b.add(p.units)
		if saved { // before hcc has compiled it
			p.write("a.cpp", "int value() { return 2; }\n")
		}
		p.run(t.Context(), b)
		c := b.found[p.u]
		if c.file == nil || c.object != nil || len(p.recent.all) != 1 {
			t.Fatalf("saved %v: %v; %d bytes in memory, %d kept", saved, b.errs[p.u], len(c.object), len(p.recent.all))
		}
		b.close()
		kept := p.keptOf(map[*unit]compiled{p.u: c})[p.u]
		if kept == nil {
			t.Fatalf("saved %v: what the program has isn't kept", saved)
		}
		if is, err := kept.open(p.u); err != nil || unlike(is.file, c.file) || is.file.Root != c.file.Root {
			t.Errorf("saved %v: another result is kept: %v", saved, err)
		}
		runs, _ := os.ReadFile(filepath.Join(p.dir, "runs"))
		p.runs = len(runs)
		p.write("a.cpp", "int value() { return 2; }\n")
		p.compiles(true, 2)
		p.write("a.cpp", "int value() { return 1; }\n")
		p.compiles(saved, 1)
	}
}

func TestRecentOrder(t *testing.T) {
	t.Parallel()
	p := newTrial(t)
	p.write("a.cpp", "int value() { return 1; }\n")
	p.compiles(true, 1)
	made := versions([]string{p.u.Source})
	for n, first := range []bool{true, true, false} {
		u := *p.u
		c := p.last
		c.made, c.all = made, []string{p.u.Source}
		p.store(&u, c, make([]byte, maxRecentSize/3), time.Now(), first)
		if n == 0 {
			p.lose(func(a *result) bool { return a.u == p.u })
		}
	}
	if len(p.recent.all) != 3 {
		t.Fatalf("%d are kept", len(p.recent.all))
	}
	kept := slices.Clone(p.recent.all)
	u := *p.u
	c := p.last
	c.made, c.all = made, []string{p.u.Source}
	p.store(&u, c, make([]byte, maxRecentSize/3), time.Now(), true)
	if !slices.Equal(p.recent.all, kept) {
		t.Error("one that is less likely to be needed took the place of another")
	}
	p.store(&u, c, make([]byte, maxRecentSize/3), time.Now(), false)
	if !slices.Equal(p.recent.all[:2], kept[1:]) {
		t.Error("the least likely one wasn't dropped")
	}
}

// Many files can be new when a source is gone, and some don't compile. A macro can make the
// names.
func TestStandIns(t *testing.T) {
	t.Parallel()
	for _, macro := range []bool{false, true} {
		t.Run(fmt.Sprintf("macro %v", macro), func(t *testing.T) {
			t.Parallel()
			p := newTrial(t)
			var said []string
			p.Notice = func(s string) { said = append(said, s) }
			p.around.settle(&build{})
			p.write("a.cpp", "int value() { return 1; }\n")
			p.compiles(true, 1)
			var files []string
			add := func(name, text string) {
				files = append(files, filepath.Join(p.dir, name))
				os.WriteFile(files[len(files)-1], []byte(text), 0o644)
			}
			for i := range 6 {
				add(fmt.Sprintf("other%d.cpp", i), fmt.Sprintf("int other%d() { return 1; } // no invalued\n", i))
			}
			add("user.cpp", "int value();\nint user() { return value(); }\n")
			text := "int value() { return 2; }\n"
			if macro {
				text = "#define NAME(x) val##x\nint NAME(ue)() { return 2; }\n"
			}
			add("b.cpp", text)
			add("broken.cpp", "#include \"missing.txt\"\nint value() { return 2; }\n")
			time.Sleep(60 * time.Millisecond)
			find := func(limit time.Duration, saved string) bool {
				turn := &hunt{until: time.Now().Add(limit), saved: func(f string) bool { return filepath.Base(f) == saved }}
				defer p.hint(turn)
				return slices.ContainsFunc(p.standIns([]*unit{p.u}, files, turn)[p.u], func(v *unit) bool { return filepath.Base(v.Source) == "b.cpp" })
			}
			if find(0, "") || len(said) != 1 || !strings.Contains(said[0], "a.cpp of a library is gone") {
				t.Errorf("without time to look, it says %q", said)
			}
			if !find(time.Minute, "b.cpp") {
				t.Error("b.cpp isn't found")
			}
			if tried := p.around.standIns; !macro && slices.ContainsFunc(slices.Collect(maps.Values(tried)), func(v *unit) bool { return strings.HasPrefix(filepath.Base(v.Source), "other") && v.current() }) {
				t.Error("files that can't be it were compiled")
			}
			p.around.hinted = map[string]bool{}
			if !find(time.Minute, "") || len(said) != 1 {
				t.Errorf("it isn't found anymore, or it says %q", said)
			}
			files = files[len(files)-1:]
			if find(time.Minute, ""); len(said) != 2 || !strings.Contains(said[1], "broken.cpp") {
				t.Errorf("nothing about the file that doesn't compile: %q", said)
			}
			p.write("missing.txt", "\n")
			if out := p.standIns([]*unit{p.u}, files, &hunt{until: time.Now().Add(time.Minute), saved: func(string) bool { return false }})[p.u]; len(out) != 1 {
				t.Error("it isn't tried again with what it lacked")
			}
		})
	}
}

// Several sources can be gone at once. Nothing is compiled twice for them, one message is
// about all, and files that don't compile don't keep hcc from the one that does.
func TestStandInsForSeveral(t *testing.T) {
	t.Parallel()
	p := newTrial(t)
	var said []string
	p.Notice = func(s string) { said = append(said, s) }
	p.around.settle(&build{})
	p.write("a.cpp", "int value() { return 1; }\n")
	p.compiles(true, 1)
	path := func(name string) string { return filepath.Join(p.dir, name) }
	write := func(name, text string) string {
		// A process that another test starts meanwhile would have the file open, and nothing could run it.
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
		if err := os.WriteFile(path(name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
		return path(name)
	}
	p.u.Args = append([]string{write("cc.sh", "#!/bin/sh\necho >> "+path("count")+"\nexec "+p.u.Args[0]+" \"$@\"\n")}, p.u.Args[1:]...)
	runs := func() int {
		b, _ := os.ReadFile(path("count"))
		os.Remove(path("count"))
		return len(b)
	}
	var gone []*unit
	for i := range 5 {
		u := *p.u
		u.Source = path(fmt.Sprintf("gone%d.cpp", i))
		gone = append(gone, &u)
	}
	hunt := func(gone []*unit, limit time.Duration, files ...string) map[*unit][]*unit {
		turn := &hunt{until: time.Now().Add(limit), saved: func(string) bool { return true }}
		defer p.hint(turn)
		return p.standIns(gone, files, turn)
	}
	broken := write("broken.cpp", "int other() { return nothing; }\n")
	hunt(gone[:1], time.Minute, broken)
	once := runs()
	said = nil
	p.around.hinted = map[string]bool{}
	if out := hunt(gone, time.Minute, broken); len(out) != 0 {
		t.Errorf("found %v", out)
	}
	if n := runs(); n > once {
		t.Errorf("%d runs of the compiler, want at most %d", n, once)
	}
	if len(said) != 1 || !strings.Contains(said[0], "gone0.cpp, gone1.cpp, gone2.cpp, 2 more of a library are gone") || !strings.HasSuffix(said[0], "so far: broken.cpp. If so, the library needs a build") {
		t.Errorf("said %q", said)
	}

	other := newTrial(t)
	other.write("a.cpp", "int second() { return 1; }\n")
	second, err := other.compileOne(other.u)
	if err != nil {
		t.Fatal(err)
	}
	last := *p.u
	last.Dir, last.Source, last.last = other.dir, other.u.Source, second
	var files []string
	for i := range 4 {
		files = append(files, write(fmt.Sprintf("bad%d.cpp", i), "int value() { return nothing; }\n"))
	}
	files = append(files, write("second.cpp", "int second() { return 2; }\n"))
	p.settings.Jobs = 1
	for i := 0; ; i++ {
		if out := hunt([]*unit{gone[0], &last}, time.Nanosecond+time.Duration(min(i, 1))*20*time.Millisecond, files...); len(out[&last]) > 0 {
			break
		} else if i == 3 {
			t.Fatal("second.cpp never gets its turn")
		}
	}
}

func TestStandInSavedMeanwhile(t *testing.T) {
	t.Parallel()
	p := newTrial(t)
	var said []string
	p.Notice = func(s string) { said = append(said, s) }
	p.around.settle(&build{})
	p.write("a.cpp", "int value() { return 1; }\n")
	p.compiles(true, 1)
	path := func(name string) string { return filepath.Join(p.dir, name) }
	for name, text := range map[string]string{
		"new.cpp": "int other() { return 1; }\n",
		"cc.sh":   "#!/bin/sh\n" + p.u.Args[0] + " \"$@\"\ncode=$?\n[ -e " + path("done") + " ] || echo >> " + path("new.cpp") + "\nexit $code\n",
	} {
		if err := os.WriteFile(path(name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.u.Args = append([]string{path("cc.sh")}, p.u.Args[1:]...)
	find := func() int {
		turn := &hunt{until: time.Now().Add(time.Minute), saved: func(string) bool { return true }}
		defer p.hint(turn)
		return len(p.standIns([]*unit{p.u}, []string{path("new.cpp")}, turn)[p.u])
	}
	if n := find(); n != 0 || len(said) != 0 {
		t.Errorf("%d results of a file that changed meanwhile, and it says %q", n, said)
	}
	p.write("done", "")
	if n := find(); n != 1 || len(said) != 0 {
		t.Errorf("%d results after the next save, and it says %q", n, said)
	}
	p.write("new.cpp", "int other() { return nothing; }\n")
	if find(); len(said) != 1 || !strings.Contains(said[0], "new.cpp") {
		t.Errorf("nothing about the mistake: %q", said)
	}
}
