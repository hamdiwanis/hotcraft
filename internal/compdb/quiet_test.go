package compdb

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestQuiet(t *testing.T) {
	for given, want := range map[string]string{
		"-Wp,-MD,a.d":                  "",
		"-Wp,-MMD,a.d,-DX=1":           "-Wp,-DX=1",
		"-Wp,-DX=1,-MMD,a.d,-MT,q,-DY": "-Wp,-DX=1,-DY",
		"-Wp,-MD -Wp,a.d -O1":          "-O1",
		"-Wp,-MD -DX -Wp,a.d,-DY":      "-DX -Wp,-DY",
		"-Xpreprocessor -MD -Xpreprocessor a.d -Xpreprocessor -DX":                 "-Xpreprocessor -DX",
		"-Xclang -dependency-file -Xclang a.d -Xclang -fno-pch-timestamp":          "-Xclang -fno-pch-timestamp",
		"-Xclang -mllvm -Xclang -info-output-file=x -mllvm -info-output-file=y":    "",
		"-mllvm -inline-threshold=5 -MJx -MFa.d":                                   "-mllvm -inline-threshold=5",
		"-Wa,-aln=a.lst,--noexecstack -Wa,--MD -Wa,a.d -Xassembler -al=x":          "-Wa,--noexecstack",
		"-MT a.c -dumpbase a.c -dumpdir x/ -O2":                                    "-O2",
		"-dynamic -dead_strip -Dda -da -Mno-modules -M -o x -ffunction-sections":   "-dynamic -dead_strip -Dda -Mno-modules -M -o x -ffunction-sections",
		"-fdiagnostics-color=always -fdiagnostics-format=json -ftime-trace=x -Wp,": "-fdiagnostics-color=always -Wp,",
	} {
		if got := strings.Join(Quiet(strings.Fields(given)), " "); got != want {
			t.Errorf("%s: %q, want %q", given, got, want)
		}
	}
}

// These have a compiler write files into the folder that it runs in, or next
// to the object file.
var writing = []string{
	"-MD", "-MMD", "-MD -MFx.d", "-MMD -MF x.d", "--write-dependencies", "--write-user-dependencies",
	"-Wp,-MD,x.d", "-Wp,-MMD,x.d", "-Wp,-MD -Wp,x.d", "-Wp,-DX=1,-MMD,x.d,-MT,q", "-Xpreprocessor -MD -Xpreprocessor x.d",
	"-MJ x.json", "-MJx.json", "-gen-cdb-fragment-path made",
	"-save-temps", "-save-temps=cwd", "-save-temps=obj", "--save-temps", "--save-temps=cwd",
	"-save-stats", "-save-stats=cwd", "--save-stats=cwd", "-Xclang -stats-file=x.stats",
	"-fstack-usage", "-fcallgraph-info", "-fcallgraph-info=su,da", "-dumpdir made/ -fstack-usage", "-dumpbase made/q -fstack-usage",
	"-fdump-tree-original", "-fdump-tree-all=x.dump", "-fdump-rtl-all", "-fdump-ipa-all", "-fdump-lang-all", "-da", "-fcompare-debug",
	"-fdump-final-insns=x.gkd", "-fdump-go-spec=x.go", "-fdump-ada-spec", "-aux-info x.X", "-aux-info=x.X",
	"-fopt-info-all=x.opt", "-fsave-optimization-record", "-foptimization-record-file=x.yaml", "-Xclang -opt-record-file -Xclang x.yaml",
	"-ftime-trace", "-ftime-trace=x.json", "-ftime-trace=made", "-Xclang -ftime-trace=x.json", "-fproc-stat-report=x.csv",
	"--serialize-diagnostics x.dia", "-serialize-diagnostics x.dia", "-Xclang -serialize-diagnostic-file -Xclang x.dia",
	"-Xclang -diagnostic-log-file -Xclang x.log", "-Xclang -header-include-file -Xclang x.h -Xclang -H",
	"-fdiagnostics-format=sarif-file", "-fdiagnostics-format=json-file", "-fdiagnostics-add-output=sarif:file=x.sarif",
	"-fdeps-format=p1689r5 -fdeps-file=x.ddi -fdeps-target=q",
	"-Xclang -dependency-file -Xclang x.d -Xclang -MT -Xclang q", "-Xclang -dependency-dot -Xclang x.dot",
	"-gsplit-dwarf", "-Xclang -split-dwarf-output -Xclang x.dwo -gsplit-dwarf",
	"--coverage", "-ftest-coverage", "-fprofile-arcs", "-fprofile-note=x.gcno -ftest-coverage", "-fprofile-generate", "-fcondition-coverage --coverage",
	"-fprofile-instr-generate -fcoverage-mapping -fcoverage-mcdc",
	"-Wa,-aln=x.lst", "-fno-integrated-as -Wa,-aln=x.lst", "-Xassembler -aln=x.lst", "-Wa,--MD,x.d", "-Wa,--MD -Wa,x.d", "-Xassembler --MD -Xassembler x.d",
	"-mllvm -info-output-file=x.txt -mllvm -stats", "-Xclang -mllvm -Xclang -info-output-file=x.txt -mllvm -stats",
	"-fcrash-diagnostics-dir=made", "-fmodules -fmodules-cache-path=made", "-fthin-link-bitcode=x.bc -flto=thin", "-ox.o", "@options",
}

func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		fi, serr := d.Info()
		if err != nil || serr != nil {
			return cmp.Or(err, serr)
		}
		files[path] = fmt.Sprintf("%v %q", fi.ModTime(), b)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

// TestWritesNothing runs hotcraft's commands for a source that the project
// compiles with each of these options.
func TestWritesNothing(t *testing.T) {
	cc := cmp.Or(os.Getenv("CC"), "cc")
	version, err := exec.Command(cc, "--version").Output()
	if err != nil {
		t.Skip(err)
	}
	clang := strings.Contains(string(version), "clang")
	run := func(dir string, args []string) error {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%q: %v\n%s", args, err, out)
		}
		return nil
	}
	project := func(t *testing.T) string {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"part.h": "#define K 1\n", "part.c": "#include \"part.h\"\nint part(void) { return K; }\n", "made/x": "", "options": "-Wp,-MD,x.d -save-temps",
		} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	var wrote atomic.Int32
	check := func(t *testing.T, options string) {
		plain := project(t)
		args := slices.Concat([]string{cc, "-g", "-O1"}, strings.Fields(options), []string{"-c", "part.c", "-o", "made/part.o"})
		before := snapshot(t, plain)
		if err := run(plain, args); err != nil {
			t.Skip(err)
		}
		delete(before, filepath.Join(plain, "made/part.o"))
		if after := snapshot(t, plain); len(after) > len(before)+1 {
			wrote.Add(1)
		}

		dir, tmp := project(t), t.TempDir()
		before = snapshot(t, dir)
		e := Entry{Dir: dir, Source: filepath.Join(dir, "part.c"), Args: args}
		e.Respond()
		deps, header := filepath.Join(tmp, "d"), filepath.Join(tmp, e.HeaderName())
		if err := os.WriteFile(header, []byte(e.Header("#include \"part.h\"\n")), 0o600); err != nil {
			t.Fatal(err)
		}
		precompile, _ := e.Precompile(header, deps, clang)
		out := filepath.Join(tmp, "out")
		for _, c := range [][]string{precompile, e.List(deps), e.Preprocess(out), e.Assembly(out, nil), e.Macros(true, e.Source), e.Macros(false, e.Source),
			{"sh", "-c", e.Alone(clang)}, e.Command(out, deps)} {
			if err := run(dir, c); err != nil {
				t.Error(err)
			}
		}
		if got := Deps(deps, dir); !slices.Contains(got, filepath.Join(dir, "part.h")) {
			t.Errorf("the headers are %q", got)
		}
		after := snapshot(t, dir)
		for path := range after {
			if after[path] != before[path] {
				t.Errorf("wrote %s", filepath.Base(path))
			}
		}
	}
	t.Run("options", func(t *testing.T) {
		for _, options := range writing {
			t.Run(options, func(t *testing.T) {
				t.Parallel()
				check(t, options)
			})
		}
	})
	if n := wrote.Load(); n < 25 {
		t.Errorf("only %d of the options have the compiler write a file", n)
	}
}

// TestProfile uses the counts that the program left next to its object file.
func TestProfile(t *testing.T) {
	cc, dir := cmp.Or(os.Getenv("CC"), "cc"), t.TempDir()
	source := filepath.Join(dir, "a.c")
	if err := os.WriteFile(source, []byte("int main(void) { return 0; }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"", "=counts"} {
		cmd := exec.Command("sh", "-c", cc+" -O2 -fprofile-generate"+folder+" -c a.c -o b.o && "+cc+" -fprofile-generate b.o -o p && ./p")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if own, _ := filepath.Glob(filepath.Join(dir, "*", "*.gcda")); folder != "" && len(own) == 0 || folder == "" && !exists(filepath.Join(dir, "b.gcda")) {
			t.Skip("only gcc keeps counts there")
		}
		e := entry(dir, source, cc+" -O2 -fprofile-use"+folder+" -Wmissing-profile -Werror -c a.c -o b.o")
		args := e.Command(filepath.Join(t.TempDir(), "a.o"), filepath.Join(t.TempDir(), "d"))
		cmd = exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("-fprofile-use%s: %v\n%s", folder, err, out)
		}
	}
}
