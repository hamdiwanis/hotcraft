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
	} {
		name := f[0]
		write(t, filepath.Join(dir, name), "#include \"a.h\"\n"+f[1]+"\n")
		run("-g", "-c", name, "-o", name+".o")
		objects = append(objects, name+".o")
		db = append(db, map[string]string{"directory": dir, "file": name, "command": cxx + " -g -c " + name + " -o " + name + ".o"})
	}
	run(objects...)
	run("-g", "-O2", "-c", "other.cpp", "-o", "other.cpp.o")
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
