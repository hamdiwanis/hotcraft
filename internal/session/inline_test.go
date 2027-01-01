package session

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestInlineExpects is about an inline function that keeps something in a register that the
// function it calls leaves alone. Nothing else of its file shows that.
func TestInlineExpects(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if b, _ := exec.Command(cxx, "--version").Output(); runtime.GOOS != "linux" || runtime.GOARCH != "arm64" || strings.Contains(string(b), "clang") {
		t.Skip("only gcc for arm64 makes such code")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command(cxx, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	const leaf = "__attribute__((noinline)) static int leaf(int x) { return x * 3 + 1; }\n"
	const use = "int uses(int x) { return twice(x, 4); }\n"
	db := []map[string]any{}
	objects := []string{"-o", "app"}
	for name, text := range map[string]string{
		"expects.cpp": leaf + "__attribute__((noinline)) inline int twice(int x, int y) { return leaf(x) + y; }\n" + use,
		"nothing.cpp": leaf + "__attribute__((noinline)) inline int once(int x) { return leaf(x); }\nint other(int x) { return once(x); }\n",
		"main.cpp":    "int uses(int), other(int);\nint main(int argc, char **) { return uses(argc) + other(argc); }\n",
	} {
		write(t, filepath.Join(dir, name), text)
		options := []string{"-O2", "-g", "-c", name, "-o", name + ".o"}
		run(options...)
		objects = append(objects, name+".o")
		db = append(db, map[string]any{"directory": dir, "file": name, "arguments": append([]string{cxx}, options...)})
	}
	run(objects...)
	b, err := json.Marshal(db)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "compile_commands.json"), string(b))
	s, err := Prepare(t.Context(), filepath.Join(dir, "compile_commands.json"), filepath.Join(dir, "app"), Settings{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Learn(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"expects.cpp": true, "nothing.cpp": false} {
		src := filepath.Join(dir, name)
		if why := s.exe.prog.Foreign[src]; why != "" {
			t.Errorf("%s: %s", name, why)
		}
		if got := s.exe.prog.Rebuilt[src] != nil; got != want {
			t.Errorf("%s: a function expects something: %v", name, got)
		}
	}
}
