// Package wincc compiles for Windows, for tests: with Microsoft's compiler and with
// clang on Windows, and with clang elsewhere, without the headers of the system.
package wincc

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Compile returns the path of an object file.
type Compile func(name, source string, options ...string) string

// Each runs a test with every compiler, and with functions in sections of their own
// or not.
func Each(t *testing.T, test func(t *testing.T, compile Compile)) {
	compilers := map[string][]string{"cl": {"cl", "/nologo"}, "clang-cl": {"clang-cl"}}
	if runtime.GOOS != "windows" {
		compilers = map[string][]string{"clang": {"clang", "--driver-mode=cl", "--target=x86_64-pc-windows-msvc"}}
	}
	found := false
	for name, c := range compilers {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		found = true
		for how, sections := range map[string][]string{"": {"/Gy-", "/Gw-"}, " with sections": {"/Gy", "/Gw"}} {
			t.Run(name+how, func(t *testing.T) {
				test(t, func(name, source string, options ...string) string {
					t.Helper()
					dir := t.TempDir()
					if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o644); err != nil {
						t.Fatal(err)
					}
					run(t, dir, slices.Concat(c, []string{"/c", "/Z7", "/Od", "/EHsc", "/GS-"}, sections, options, []string{"/Foa.obj", name}))
					return filepath.Join(dir, "a.obj")
				})
			})
		}
	}
	if !found {
		t.Skip("no compiler for Windows")
	}
}

// Link makes a program of object files that need no library, and returns its path. It
// begins with main.
func Link(t *testing.T, objects ...string) string {
	t.Helper()
	linker := "lld-link"
	if runtime.GOOS == "windows" {
		linker = "link"
	}
	if _, err := exec.LookPath(linker); err != nil {
		t.Skip("no linker for Windows")
	}
	dir := t.TempDir()
	run(t, dir, append([]string{linker, "/nologo", "/debug", "/incremental:no", "/entry:main", "/subsystem:console", "/nodefaultlib", "/opt:noref", "/out:app.exe"}, objects...))
	return filepath.Join(dir, "app.exe")
}

func run(t *testing.T, dir string, args []string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}
