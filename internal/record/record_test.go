package record

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hamdiwanis/hotcraft/internal/compdb"
	"github.com/hamdiwanis/hotcraft/internal/image"
	"github.com/hamdiwanis/hotcraft/internal/trust"
)

func TestMain(m *testing.M) {
	Compile()
	if os.Getenv(logVar) != "" {
		fmt.Println("a link that hcc doesn't recognise")
		os.Exit(99) // or the build would run these tests, and so on
	}
	os.Exit(m.Run())
}

func run(dir string, args []string) error {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	return cmd.Run()
}

type folder struct {
	*testing.T
	dir string
	r   *Recorder
}

func both(t *testing.T, test func(f *folder)) {
	for _, with := range []string{"library", "links"} {
		t.Run(with, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("HOTCRAFT_RECORD_WITH", with)
			t.Setenv("HOME", tmp)
			t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
			for v, def := range map[string]string{"CC": "cc", "CXX": "c++"} {
				if os.Getenv(v) == "" {
					t.Setenv(v, def)
				}
			}
			dir, err := filepath.EvalSymlinks(tmp)
			if err != nil {
				t.Fatal(err)
			}
			f := &folder{T: t, dir: filepath.Join(dir, "a folder")}
			os.Mkdir(f.dir, 0o755)
			if f.r, err = Open(context.Background(), f.dir); err != nil {
				t.Fatal(err)
			}
			test(f)
		})
	}
}

func (f *folder) write(files ...string) {
	f.Helper()
	for i := 0; i < len(files); i += 2 {
		p := filepath.Join(f.dir, files[i])
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(files[i+1]), 0o755); err != nil {
			f.Fatal(err)
		}
	}
}

func (f *folder) build(script string) (string, error) {
	f.Helper()
	env, err := f.r.Begin()
	if err != nil {
		f.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir, cmd.Env = f.dir, env
	cmd.Stdin = strings.NewReader("int from_stdin;")
	out, err := cmd.CombinedOutput()
	if err := f.r.End(); err != nil {
		f.Fatal(err)
	}
	return string(out), err
}

func (f *folder) sh(script string) {
	f.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = f.dir
	if out, err := cmd.CombinedOutput(); err != nil {
		f.Fatalf("%s: %v\n%s", script, err, out)
	}
}

func (f *folder) builds(script string) {
	f.Helper()
	if out, err := f.build(script); err != nil {
		f.Fatalf("%s: %v\n%s", script, err, out)
	}
}

// load returns "file: options" for each file, and the missing ones.
func (f *folder) load(program string) (known map[string]string, missing string) {
	f.Helper()
	program = filepath.Join(f.dir, program)
	im, err := image.Open(program)
	if err != nil {
		f.Fatal(err)
	}
	entries, lost, err := Load(f.r.Path, program, im.Sources(), 2, nil, run)
	if err != nil {
		f.Fatal(err)
	}
	name := func(p string) string {
		rel, _ := filepath.Rel(real(f.dir), real(p)) // a build may say it with a link or without
		return rel
	}
	known = map[string]string{}
	for _, e := range entries {
		var o []string
		for _, a := range e.Args[1:] {
			if strings.HasPrefix(a, "-D") {
				o = append(o, a)
			}
		}
		known[name(e.Source)] = strings.Join(o, " ")
		f.compiles(e)
	}
	for i := range lost {
		lost[i] = name(lost[i])
	}
	return known, strings.Join(lost, " ")
}

func (f *folder) compiles(e compdb.Entry) {
	f.Helper()
	args := e.Command(filepath.Join(f.TempDir(), "a.o"), filepath.Join(f.TempDir(), "a.d"))
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = e.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		f.Errorf("%q: %v\n%s", args, err, out)
	}
}

func (f *folder) wants(program string, want map[string]string, missing string) {
	f.Helper()
	known, lost := f.load(program)
	if fmt.Sprint(known) != fmt.Sprint(want) || lost != missing {
		f.Errorf("%s: got %v without %q, want %v without %q", program, known, lost, want, missing)
	}
}

const mainFile = "int f(void); int main(void) { return f(); }\n"

func TestBuilds(t *testing.T) {
	for name, script := range map[string]string{
		"plain":         `$CC -g -c main.c && cd "sub dir" && $CC -g -DF=1 -c f.c -o f.o && cd .. && $CC main.o "sub dir/f.o" -o p`,
		"one command":   `$CC -g -c main.c && $CC -g -DF=1 -o p main.o "sub dir/f.c"`,
		"archive":       `$CC -g -c main.c; $CC -g -DF=1 -c "sub dir/f.c"; ar cr libf.a f.o; $CC -g main.o -L. -lf -o p`,
		"moved":         `$CC -g -c main.c -o m.tmp; mv m.tmp main.o; $CC -g -DF=1 -c "sub dir/f.c"; $CC main.o f.o -o p.tmp; mv -f p.tmp p`,
		"response file": `echo '-g -DF=1 "sub dir/f.c"' > args; $CC -c @args; rm args; $CC -g -c main.c; echo main.o f.o > args; $CC @args -o p; rm args`,
		"own PATH":      `ln -s "$REAL" bin/gcc; $CC -g -c main.c; PATH=$PWD/bin:$PATH; gcc -g -DF=1 -c "sub dir/f.c"; gcc main.o f.o -o p`,
		"links":         `ln -s "$(command -v $CC)" bin/mine; $CC -g -c main.c; bin/mine -g -DF=1 -c "sub dir/f.c"; PATH=$PWD/bin:$PATH; mine main.o f.o -o p`,
		"script":        `export PATH=$PWD/bin:$PATH; wrap -c main.c -o main.o; wrap -DF=1 -c "sub dir/f.c" -o f.o; wrap main.o f.o -o p`,
	} {
		t.Run(name, func(t *testing.T) {
			both(t, func(f *folder) {
				f.write("main.c", mainFile, "sub dir/f.c", "int f(void) { return F; }\n", "bin/wrap", "#!/bin/sh\nexec $CC -g \"$@\"\n")
				f.Setenv("REAL", f.which("CC"))
				f.builds(script)
				want, missing := map[string]string{"main.c": "", "sub dir/f.c": "-DF=1"}, ""
				switch {
				case name == "own PATH" && runtime.GOOS == "darwin":
					want, missing = nil, "main.c sub dir/f.c" // nor does clang look for its linker in PATH
				case name == "own PATH" && strings.HasSuffix(f.Name(), "links"):
					delete(want, "sub dir/f.c") // its compiler comes before the links
					missing = "sub dir/f.c"
				}
				f.wants("p", want, missing)
			})
		})
	}
}

func TestCompilerPath(t *testing.T) {
	both(t, func(f *folder) {
		f.write("main.c", mainFile, "f.c", "int f(void) { return F; }\n", "x/mycc", "#!/bin/sh\nexec "+os.Getenv("CC")+" -g \"$@\"\n")
		f.Setenv("CC", filepath.Join(f.dir, "x", "mycc"))
		if strings.Contains(f.dir, " ") { // CC can't have a space in its path
			short := filepath.Join(f.TempDir(), "mycc")
			os.Symlink(os.Getenv("CC"), short)
			f.Setenv("CC", short)
		}
		var err error
		if f.r, err = Open(context.Background(), f.dir); err != nil {
			f.Fatal(err)
		}
		f.builds(`$CC -DF=1 main.c f.c -o p`)
		f.wants("p", map[string]string{"main.c": "-DF=1", "f.c": "-DF=1"}, "")
	})
}

func TestFolders(t *testing.T) {
	both(t, func(f *folder) {
		f.Chdir(f.dir)
		here, err := Open(context.Background(), ".")
		if err != nil || here.Path != f.r.Path {
			f.Errorf("%v %v, want %s", here, err, f.r.Path)
		}
		f.Chdir("..")
		if up, err := Open(context.Background(), "."); err != nil || up.Path == f.r.Path {
			f.Errorf("%v %v: the same as for another folder", up, err)
		}
		if fi, err := os.Stat(filepath.Dir(f.r.Path)); err != nil || fi.Mode().Perm() != 0o700 {
			f.Errorf("others can read the recordings: %v %v", fi, err)
		}
	})
}

func TestLinkedFolder(t *testing.T) {
	both(t, func(f *folder) {
		f.write("a.c", mainFile, "b.c", "int f(void) { return B; }\n")
		link := filepath.Join(filepath.Dir(f.dir), "link")
		if err := os.Symlink(f.dir, link); err != nil {
			f.Fatal(err)
		}
		f.dir = link
		f.builds(`cd ../link && $CC -g -DB=2 a.c b.c -o app`)
		f.wants("app", map[string]string{"a.c": "-DB=2", "b.c": "-DB=2"}, "")
	})
}

func TestTransparent(t *testing.T) {
	both(t, func(f *folder) {
		f.write("bad.c", "int x = ;\n", "sleep.c", "int main(void) { return 7; }\n")
		for _, script := range []string{
			`$CC -c bad.c`,
			`$CC -x c -E -P - | grep -v '^$'`,
			`$CC -c no-such-file.c; echo $?`,
			`$CC sleep.c -o s -fsanitize=address && ./s`,
			`$CXX --version | head -1`,
		} {
			cmd := exec.Command("sh", "-c", script)
			cmd.Dir = f.dir
			cmd.Stdin = strings.NewReader("int from_stdin;")
			want, wantErr := cmd.CombinedOutput()
			got, err := f.build(script)
			got = strings.ReplaceAll(got, f.which("CC"), os.Getenv("CC"))
			if got != strings.ReplaceAll(string(want), f.which("CC"), os.Getenv("CC")) || fmt.Sprint(err) != fmt.Sprint(wantErr) {
				f.Errorf("%s: %q (%v), without recording %q (%v)", script, got, err, want, wantErr)
			}
		}
	})
}

func (f *folder) which(v string) string {
	p, err := exec.LookPath(os.Getenv(v))
	if err != nil {
		f.Fatal(err)
	}
	return p
}

func TestParallel(t *testing.T) {
	both(t, func(f *folder) {
		want := map[string]string{"main.c": ""}
		f.write("main.c", "int main(void) { return 0; }\n")
		script := "$CC -g -c main.c & "
		for i := range 30 {
			f.write(fmt.Sprintf("f%d.c", i), fmt.Sprintf("int f%d(void) { return N; }\n", i))
			script += fmt.Sprintf("$CC -g -DN=%d -c f%d.c & ", i, i)
			want[fmt.Sprintf("f%d.c", i)] = fmt.Sprintf("-DN=%d", i)
		}
		f.builds(script + "wait; $CC *.o -o p")
		f.wants("p", want, "")
	})
}

// TestVariables compiles files again that only compile the same way with a
// variable that the build had set or removed.
func TestVariables(t *testing.T) {
	both(t, func(f *folder) {
		f.write("a/conf.h", "#define F 1\n", "b/conf.h", "#define F 2\n", "main.c", mainFile, "f.c", "#include <conf.h>\nint f(void) { return F; }\n",
			"g.c", "#if __has_include(<conf.h>)\n#error\n#endif\nint g;\n")
		starts := func(source, want string) {
			f.Helper()
			entries, _, err := Load(f.r.Path, filepath.Join(f.dir, "p"), nil, 2, nil, run)
			if err != nil {
				f.Fatal(err)
			}
			i := slices.IndexFunc(entries, func(e compdb.Entry) bool { return filepath.Base(e.Source) == source })
			if i < 0 {
				f.Fatalf("no command for %s in %v", source, entries)
			}
			f.compiles(entries[i])
			if got := strings.Join(entries[i].Args, " "); !strings.HasPrefix(got, want+" ") {
				f.Errorf("%s: %q, want it to start with %q", source, got, want)
			}
		}
		cc := f.which("CC")
		f.Setenv("CPATH", "a")
		f.builds(`$CC -g -c main.c; CPATH=b $CC -g -c f.c; (unset CPATH; $CC -g -c g.c); $CC main.o f.o g.o -o p`)
		starts("main.c", cc+" -g")
		starts("f.c", "env CPATH=b "+cc+" -g")
		starts("g.c", "env -u CPATH "+cc+" -g")
		f.Setenv("CPATH", "b")
		starts("f.c", cc+" -g")
		starts("main.c", "env CPATH=a "+cc+" -g")
		os.Unsetenv("CPATH")
		starts("g.c", cc+" -g")

		b, err := os.ReadFile(f.r.Path)
		if err != nil {
			f.Fatal(err)
		}
		old := regexp.MustCompile(`,"Env":(\[[^]]*\]|null)`).ReplaceAll(b, nil)
		if err := os.WriteFile(f.r.Path, old, 0o600); err != nil || len(old) == len(b) {
			f.Fatal(err)
		}
		if all, err := read(f.r.Path); err != nil || slices.ContainsFunc(slices.Collect(maps.Values(all)), func(p *product) bool { return len(p.Compiles) > 0 }) {
			f.Errorf("%v %v: a recording without the variables counts", all, err)
		}
	})
}

func TestSecrets(t *testing.T) {
	both(t, func(f *folder) {
		f.write("p.c", "int main(void) { return 0; }\n")
		f.Setenv("NIX_CONFIG", "access-tokens = github.com=hunter2")
		f.Setenv("NIX_CFLAGS_COMPILE", "-DA=1")
		f.builds(`$CC -g p.c -o p`)
		b, err := os.ReadFile(f.r.Path)
		if err != nil || strings.Contains(string(b), "hunter2") || !strings.Contains(string(b), "NIX_CFLAGS_COMPILE=-DA=1") {
			f.Errorf("%v: %s", err, b)
		}
		old := strings.ReplaceAll(string(b), `"NIX_CFLAGS_COMPILE=`, `"NIX_CONFIG=hunter2","NIX_CFLAGS_COMPILE=`)
		if err := os.WriteFile(f.r.Path, []byte(old), 0o600); err != nil {
			f.Fatal(err)
		}
		os.Unsetenv("NIX_CONFIG")
		os.Unsetenv("NIX_CFLAGS_COMPILE")
		entries, _, err := Load(f.r.Path, filepath.Join(f.dir, "p"), nil, 2, nil, run)
		if err != nil || len(entries) != 1 || !slices.Contains(entries[0].Args, "NIX_CFLAGS_COMPILE=-DA=1") || strings.Contains(fmt.Sprint(entries), "hunter2") {
			f.Errorf("%v: %v", err, entries)
		}
		f.builds(`touch p.c`)
		if b, err := os.ReadFile(f.r.Path); err != nil || strings.Contains(string(b), "hunter2") {
			f.Errorf("the next build keeps it: %v %s", err, b)
		}
	})
}

func TestRecordingOfOthers(t *testing.T) {
	both(t, func(f *folder) {
		f.write("p.c", "int main(void) { return 0; }\n")
		f.builds(`$CC -g p.c -o p`)
		p, cache := filepath.Join(f.dir, "p"), filepath.Dir(filepath.Dir(filepath.Dir(f.r.Path)))
		if got := find(p, cache, ""); got != f.r.Path {
			f.Errorf("found %q", got)
		}
		os.Chmod(f.r.Path, 0o666)
		if got := find(p, cache, ""); got != "" {
			f.Errorf("found %q", got)
		}
		if _, _, err := Load(f.r.Path, p, nil, 2, nil, run); !errors.As(err, new(*trust.Foreign)) {
			f.Errorf("read what everybody can write to: %v", err)
		}
	})
}

func TestWhichCommand(t *testing.T) {
	both(t, func(f *folder) {
		f.write("main.c", mainFile, "f.c", "int f(void) { return F; }\n", "other/main.c", "int main(void) { return 0; }\n",
			"conftest.c", "int main(void) { return 0; }\n")
		f.builds(`$CC -g -c main.c; $CC -g -DF=1 -c f.c -o f1.o; $CC -g -DF=2 -c f.c -o f2.o; $CC -g -DF=3 -fPIC -shared f.c -o f3.so
			$CC conftest.c -o conftest; rm conftest.c
			$CC main.o f2.o -o p; $CC main.o f1.o -o q; $CC -g other/main.c -o r; cp p copy`)
		f.wants("p", map[string]string{"main.c": "", "f.c": "-DF=2"}, "")
		f.wants("q", map[string]string{"main.c": "", "f.c": "-DF=1"}, "")
		f.wants("r", map[string]string{"other/main.c": "", "f.c": "-DF=3"}, "") // it may load f3.so
		f.wants("copy", map[string]string{"main.c": "", "f.c": "-DF=2"}, "")
	})
}

func TestFind(t *testing.T) {
	both(t, func(f *folder) {
		f.write("main.c", "int main(void) { return 0; }\n")
		p := filepath.Join(f.dir, "p")
		if got := Find(p); got != "" {
			t.Errorf("found %s before the build", got)
		}
		f.builds(`$CC -g main.c -o p`)
		if got := Find(p); got != f.r.Path {
			t.Errorf("found %q, want %s", got, f.r.Path)
		}
		if got := Find(filepath.Join(f.dir, "main.c")); got != "" {
			t.Errorf("found %s for something else", got)
		}

		// A newer one, from another folder.
		r, err := Open(t.Context(), f.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		f.r = r
		time.Sleep(20 * time.Millisecond)
		f.builds(`$CC -g -DNEW main.c -o p`)
		if got := Find(p); got != r.Path {
			t.Errorf("found %q, want the newer %s", got, r.Path)
		}

		// With sudo, root gets a copy.
		cache, root := filepath.Dir(filepath.Dir(filepath.Dir(r.Path))), f.TempDir()
		got := find(p, root, cache)
		if rel, err := filepath.Rel(root, got); err != nil || !filepath.IsLocal(rel) || !Is(got) {
			t.Fatalf("found %q, want a copy in %s", got, root)
		}
		f.r = &Recorder{Path: got}
		f.wants("p", map[string]string{"main.c": "-DNEW"}, "")
		if again := find(p, root, cache); again != got {
			t.Errorf("found %q, want the copy", again)
		}
	})
}

func TestOtherProgram(t *testing.T) {
	both(t, func(f *folder) {
		f.write("main.c", mainFile, "f.c", "int f(void) { return F; }\n")
		f.sh(`$CC -g -DF=1 main.c f.c -o p`)
		f.builds(`$CC -g -c main.c; $CC -g -DF=2 -c f.c; $CC main.o f.o -o q`)
		f.wants("p", map[string]string{}, "f.c main.c")
	})
}

func TestRebuilt(t *testing.T) {
	both(t, func(f *folder) {
		f.write("main.c", mainFile, "f.c", "int f(void) { return F; }\n")
		f.builds(`$CC -g -c main.c; $CC -g -DF=1 -c f.c; $CC main.o f.o -o p`)
		f.sh(`$CC -g -DF=1 -c f.c`)
		f.wants("p", map[string]string{"main.c": "", "f.c": "-DF=1"}, "")
		source := filepath.Join(f.dir, "f.c")
		if !Compiled(f.r.Path, source) {
			f.Error("f.c was compiled")
		}
		f.sh(`$CC -g -DF=2 -c f.c; $CC main.o f.o -o p`)
		f.wants("p", map[string]string{"main.c": ""}, "f.c")
		if Compiled(f.r.Path, source) {
			f.Error("f.c was compiled by another build")
		}
		f.builds(`cp f.o g.o; $CC main.o g.o -o q`) // f.o is still from the other build
		f.wants("q", map[string]string{"main.c": ""}, "f.c")
		f.builds(`$CC -g -DF=2 -c f.c; $CC main.o f.o -o p`)
		f.wants("p", map[string]string{"main.c": "", "f.c": "-DF=2"}, "")

		// This one doesn't compile, so the object file is still the old one.
		f.sh(`cp -p f.o keep.o`)
		f.build(`$CC -g -DF= -c f.c; cp -p keep.o f.o`)
		f.wants("p", map[string]string{"main.c": "", "f.c": "-DF=2"}, "")

		f.r.Discard([]string{source})
		if exists(filepath.Join(f.dir, "f.o")) || !exists(filepath.Join(f.dir, "main.o")) {
			f.Error("want only f.o deleted")
		}
	})
}

// The next build begins right after an object file was made.
func TestFailedAtOnce(t *testing.T) {
	dir := t.TempDir()
	source, object := filepath.Join(dir, "f.c"), filepath.Join(dir, "f.o")
	for _, f := range []string{source, object} {
		if err := os.WriteFile(f, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	compile := func(option string) []*command {
		return []*command{{path: "/bin/gcc", dir: dir, args: []string{"gcc", option, "-c", "f.c"}}}
	}
	fi, err := os.Stat(object)
	if err != nil {
		t.Fatal(err)
	}
	all := made{}
	all.add(compile("-DF=1"), nil, fi.ModTime())
	for _, began := range []time.Time{fi.ModTime(), fi.ModTime().Add(time.Millisecond)} {
		all.add(compile("-DF=2"), nil, began)
		p := all[real(object)]
		if p == nil || len(p.Compiles) != 1 || !slices.Contains(p.Compiles[0].Args, "-DF=1") {
			t.Fatalf("a command that failed counts: %+v", p)
		}
	}
	delete(all, real(object))
	if all.add(compile("-DF=2"), nil, fi.ModTime().Add(time.Millisecond)); len(all) != 0 {
		t.Errorf("a command that made nothing counts: %v", all)
	}
}

func TestCcache(t *testing.T) {
	if _, err := exec.LookPath("ccache"); err != nil {
		t.Skip(err)
	}
	both(t, func(f *folder) {
		f.Setenv("CCACHE_DIR", filepath.Join(f.dir, "ccache"))
		f.write("main.c", mainFile, "f.c", "int f(void) { return F; }\n")
		for range 2 { // the second time, the compiler doesn't run
			f.builds(`rm -f *.o; ccache $CC -g -c main.c; ccache $CC -g -DF=1 -c f.c; $CC main.o f.o -o p`)
			f.wants("p", map[string]string{"main.c": "", "f.c": "-DF=1"}, "")
		}
	})
}

// After hcc has ended, a stranger can put something else where its log was.
func TestPathOfAnother(t *testing.T) {
	both(t, func(f *folder) {
		f.write("main.c", "int main(void) { return 0; }\n")
		mine := filepath.Join(f.dir, "log")
		for how, put := range map[string]func(log string) error{
			"nothing": func(string) error { return nil },
			"link":    func(log string) error { return errors.Join(os.Remove(log), os.Symlink(mine, log)) },
			"name":    func(log string) error { return errors.Join(os.Remove(log), os.Link(mine, log)) },
			"pipe":    func(log string) error { return errors.Join(os.Remove(log), syscall.Mkfifo(log, 0o600)) },
			"owner":   func(log string) error { return os.Chown(log, 65534, 65534) },
			"folder": func(log string) error {
				return errors.Join(os.RemoveAll(filepath.Dir(log)), os.Symlink(f.dir, filepath.Dir(log)))
			},
		} {
			if how == "owner" && os.Geteuid() != 0 {
				continue // only root can give files away
			}
			f.write("log", "")
			env, err := f.r.Begin()
			log := f.r.log
			if err = errors.Join(err, put(log)); err != nil {
				t.Fatal(err)
			}
			var pipe *os.File
			if how == "pipe" { // with a reader, a write would work
				if pipe, err = os.OpenFile(log, os.O_RDONLY|syscall.O_NONBLOCK, 0); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			cmd := exec.CommandContext(ctx, "sh", "-c", "exec $CC -g main.c -o p")
			cmd.Dir, cmd.Env = f.dir, env
			out, err := cmd.CombinedOutput()
			cancel()
			if err != nil {
				t.Errorf("%s: %v\n%s", how, err, out)
			}
			n := 0
			if pipe != nil {
				n, _ = pipe.Read(make([]byte, 1))
				pipe.Close()
			} else if b, err := os.ReadFile(log); err == nil {
				n = len(b)
			} else if how != "folder" {
				t.Error(err)
			}
			if b, err := os.ReadFile(mine); err != nil || len(b) > 0 || (n > 0) != (how == "nothing") {
				t.Errorf("%s: the build wrote %d bytes there and %d into another file, %v", how, n, len(b), err)
			}
			os.RemoveAll(filepath.Dir(log))
		}
	})
}

// A build that is over has used what its response files had then. One that has
// another text by now was only for one command.
func TestRecordedResponse(t *testing.T) {
	both(t, func(f *folder) {
		f.write("p.c", "int main() { return K - 5; }\n")
		f.write("more.rsp", "-DM")
		f.write("p.rsp", "-DK=5 @more.rsp")
		f.write("tmp.rsp", "-DT=1")
		f.builds(`$CC -g @p.rsp @tmp.rsp -c p.c -o p.o && $CC p.o -o p`)
		f.write("tmp.rsp", "-DT=2")
		files := compdb.Files{}
		entries, _, err := Load(f.r.Path, filepath.Join(f.dir, "p"), nil, 2, files, run)
		if err != nil || len(entries) != 1 {
			f.Fatal(entries, err)
		}
		e := entries[0]
		for _, o := range []string{"-DK=5", "-DM", "-DT=1"} {
			if !slices.Contains(e.Args, o) {
				f.Errorf("no %s in %q", o, e.Args)
			}
		}
		f.write("tmp.rsp", "-DT=33")
		if now := e.Follow(files); !now.Alike(e) {
			f.Errorf("a file for one command counts: %q", now.Args)
		}
		for _, name := range []string{"p.rsp", "more.rsp"} {
			b, _ := os.ReadFile(filepath.Join(f.dir, name))
			f.write(name, string(b)+" -DNEW")
			now := e.Follow(files)
			if options, harmless := now.Changed(&e); now.Alike(e) || harmless || !slices.Equal(options, []string{name}) || !slices.Equal(now.Args, e.Args) {
				f.Errorf("%s: %q %v", name, options, harmless)
			}
			e = now
		}
		os.Remove(filepath.Join(f.dir, "p.rsp"))
		if now := e.Follow(files); !now.Alike(e) {
			f.Error("a build may delete the file")
		}
	})
}
