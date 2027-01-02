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

// Each runs a test with every compiler, and with functions in sections of their own
// or not. compile returns the path of the object file.
func Each(t *testing.T, test func(t *testing.T, compile func(name, source string, options ...string) string)) {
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
					args := slices.Concat(c[1:], []string{"/c", "/Z7", "/Od", "/EHsc", "/GS-"}, sections, options, []string{"/Foa.obj", name})
					cmd := exec.Command(c[0], args...)
					cmd.Dir = dir
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("%v\n%s\n%s", err, out, source)
					}
					return filepath.Join(dir, "a.obj")
				})
			})
		}
	}
	if !found {
		t.Skip("no compiler for Windows")
	}
}
