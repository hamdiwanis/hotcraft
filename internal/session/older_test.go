package session

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// The program is newer than a header, but its object files are older. That says
// nothing about another build's object file, or if the program has nothing of
// it. The program's code still shows that other.cpp lacks the change.
func TestOlderObjects(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(cxx, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	const header = "enum { one = %d };\nint later();\ntemplate <class T> T twice(T x) { return x + x + one; }\ntemplate <class T> T never(T x) { return x; }\ninline int unused() { return one; }\n"
	write(t, filepath.Join(dir, "a.h"), fmt.Sprintf(header, 1))
	var db []map[string]string
	objects := []string{"-o", "app"}
	for _, f := range [][2]string{
		{"main.cpp", "int main(int n, char **) { switch (n) { case 1: return 7; case 2: return 5; case 3: return 9; case 4: return 2; case 5: return 11; case 6: return 6; } return one; }"},
		{"first.cpp", "template int twice(int);"},
		{"second.cpp", "template int twice(int);"},
		{"table.cpp", "extern const int table[]; const int table[] = {one, 2};"},
		{"empty.cpp", "#ifdef NEVER\nint more() { return one; }\n#endif"},
		{"declared.cpp", "extern int more; struct S { int a() { return one; } };"},
		{"other.cpp", "int other() { return one; }"},
		{"same.cpp", "int same() { return 3; }"},
	} {
		name := f[0]
		write(t, filepath.Join(dir, name), "#include \"a.h\"\n"+f[1]+"\n")
		run("-g", "-c", name, "-o", name+".o")
		objects = append(objects, name+".o")
		db = append(db, map[string]string{"directory": dir, "file": name, "command": cxx + " -g -c " + name + " -o " + name + ".o"})
	}
	run(objects...)
	run("-g", "-O2", "-c", "other.cpp", "-o", "other.cpp.o")
	run("-g", "-O2", "-c", "same.cpp", "-o", "same.cpp.o")
	b, err := json.Marshal(db)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "compile_commands.json"), string(b))
	time.Sleep(20 * time.Millisecond)
	write(t, filepath.Join(dir, "a.h"), fmt.Sprintf(header, 2))
	time.Sleep(20 * time.Millisecond)
	app := filepath.Join(dir, "app")
	if err := os.Chtimes(app, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}
	s, err := Prepare(context.Background(), filepath.Join(dir, "compile_commands.json"), app, Settings{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var lacks []string
	for source := range s.basis.behind {
		lacks = append(lacks, filepath.Base(source))
	}
	slices.Sort(lacks)
	want := []string{"first.cpp", "main.cpp", "table.cpp"}
	if runtime.GOOS == "darwin" { // its programs only have the paths of their object files, so another build's isn't seen
		want = slices.Insert(want, 2, "other.cpp")
	}
	if !slices.Equal(lacks, want) {
		t.Errorf("%q lack a change, want %q", lacks, want)
	}
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	var unsure []string
	for source := range s.exe.prog.Unsure {
		unsure = append(unsure, filepath.Base(source))
	}
	slices.Sort(unsure)
	if want := []string{"first.cpp", "main.cpp", "other.cpp", "table.cpp"}; !slices.Equal(unsure, want) {
		t.Errorf("can't patch %q, want %q", unsure, want)
	}
}

// A file is saved while the build compiles it, so its object file is newer.
// Only the text in it shows whether the build has the save.
func TestDoubted(t *testing.T) {
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	const text = "const char *label(void) { return \"v1\"; }\nint main(void) { return label()[1] == '2'; }\n"
	other := strings.Replace(text, "v1", "v2", 1)
	for name, c := range map[string]struct {
		saved   string
		noticed bool // or only a compile shows that the program has the file
	}{"other text": {other, true}, "as it was": {text + "\n", true}, "other text, not noticed": {other, false}, "as it was, not noticed": {text + "\n", false}} {
		t.Run(name, func(t *testing.T) {
			saved := c.saved
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			source, object, app := filepath.Join(dir, "a.c"), filepath.Join(dir, "a.o"), filepath.Join(dir, "app")
			compile := []string{cc, "-g", "-c", source, "-o", object}
			write(t, source, text)
			for _, args := range [][]string{compile, {cc, "-o", app, object}} {
				if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			b, err := json.Marshal([]map[string]any{{"directory": dir, "file": source, "arguments": compile}})
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "compile_commands.json"), string(b))
			began := time.Now()
			time.Sleep(20 * time.Millisecond)
			write(t, source, saved)
			time.Sleep(20 * time.Millisecond)
			for _, f := range []string{object, app} {
				if err := os.Chtimes(f, time.Now(), time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			s, err := Prepare(context.Background(), filepath.Join(dir, "compile_commands.json"), app, Settings{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if c.noticed {
				s.Doubt(map[string]bool{source: true}, nil, began, nil)
			} else {
				s.Doubt(nil, nil, began, nil)
			}
			_, done, err := s.changes()
			if err == nil {
				done(false)
			}
			if lacks := saved != text+"\n"; (err != nil) != lacks || (len(s.Lacking()) > 0) != lacks {
				t.Errorf("the program lacks %q, and can start again: %v", s.Lacking(), err)
			}
		})
	}
}
