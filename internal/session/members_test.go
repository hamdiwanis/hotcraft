package session

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Only the names of the files with the debug information tell which of two
// programs a source belongs to.
func TestSplitPrograms(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ELF only")
	}
	t.Parallel()
	files := map[string]string{"app/main.c": "int part(int);\nint main(int n, char **v) { return part(n) + n; }\n", "tst/main.c": "int part(int);\nint main(void) { return part(3); }\n",
		"tst/test.c": "static int count;\nint test(void) { return count++; }\n", "app/part.c": "int part(int x) { return x + 1; }\n", "app/run.c": "int main(void) { return 7; }\n"}
	tst := []string{"app/part.c", "tst/main.c", "tst/test.c"}
	for name, c := range map[string]struct {
		options string
		change  func(t *testing.T, build string)
		unsure  string // why, if it can't be told
	}{
		"DWARF 4":     {options: "-g -gdwarf-4 -gsplit-dwarf"},
		"DWARF 5":     {options: "-g -gdwarf-5 -gsplit-dwarf"},
		"in the same": {options: "-g -gsplit-dwarf=single"},
		"compressed":  {options: "-g -gsplit-dwarf -gz"},
		"the other isn't built": {options: "-g -gsplit-dwarf", change: func(t *testing.T, build string) {
			for _, f := range []string{"main.o", "main.dwo", "run.o", "run.dwo"} {
				os.Remove(filepath.Join(build, "app", f))
			}
		}},
		"called in another way": {options: "-g -gsplit-dwarf -ffile-prefix-map=DIR=/elsewhere"},
		"neither": {options: "-g -gsplit-dwarf -ffile-prefix-map=DIR=/elsewhere", unsure: " at all", change: func(t *testing.T, build string) {
			os.Remove(filepath.Join(build, "app/run.o"))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.Contains(c.options, "=single") && !strings.Contains(os.Getenv("CC"), "clang") {
				t.Skip("only clang has it")
			}
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			build := filepath.Join(dir, "build")
			run := func(args ...string) {
				t.Helper()
				cmd := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), args...)
				cmd.Dir = build
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			var db []map[string]any
			link := []string{"-o", "test"}
			for f, text := range files {
				os.MkdirAll(filepath.Join(dir, filepath.Dir(f)), 0o755)
				os.MkdirAll(filepath.Join(build, filepath.Dir(f)), 0o755)
				write(t, filepath.Join(dir, f), text)
				o := strings.TrimSuffix(f, ".c") + ".o"
				args := append(strings.Fields(strings.ReplaceAll(c.options, "DIR", dir)), "-c", "../"+f, "-o", o)
				run(args...)
				if slices.Contains(tst, f) {
					link = append(link, o)
				}
				db = append(db, map[string]any{"directory": build, "file": "../" + f, "arguments": append([]string{cmp.Or(os.Getenv("CC"), "cc")}, args...)})
			}
			run(link...)
			if c.change != nil {
				c.change(t, build)
			}
			b, err := json.Marshal(db)
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(build, "compile_commands.json"), string(b))
			s, err := Prepare(context.Background(), filepath.Join(build, "compile_commands.json"), filepath.Join(build, "test"), Settings{})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Learn(); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, u := range s.units {
				f, _ := filepath.Rel(dir, u.Source)
				got = append(got, f)
			}
			slices.Sort(got)
			unsure := s.Unsure()
			if c.unsure != "" {
				if why := unsure[filepath.Join(dir, "app/run.c")]; !strings.HasSuffix(why, c.unsure) {
					t.Errorf("%q, not %q", why, c.unsure)
				}
			} else if !slices.Equal(got, tst) || len(unsure) > 0 {
				t.Errorf("the program has %q, want %q; refused: %q", got, tst, unsure)
			}
		})
	}
}
