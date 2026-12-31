package image

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// On macOS, the linker leaves the debug information in the object files.
func TestCopiesInObjects(t *testing.T) {
	if _, err := exec.LookPath("clang"); err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	for name, text := range map[string]string{
		"shared.h":           "static inline int twice(int n) { return n * 2; }\nint shared(int);\n",
		"main.c":             "#include \"shared.h\"\nint main(void) { return twice(1); }\n",
		"plain_file_name.c":  "#include \"shared.h\"\nint plain(void) { return shared(1); }\n",
		"copies_file_name.c": "#include \"shared.h\"\nint tools(void) { return twice(shared(1)); }\n",
	} {
		if err := os.WriteFile(at(name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	files := []string{"main", "plain_file_name", "copies_file_name"}
	for _, options := range [][]string{{"-O0", "-gdwarf-4"}, {"-O2", "-gdwarf-5"}} {
		for _, f := range files {
			run("clang", append(options, "-target", "arm64-apple-macos13", "-c", at(f+".c"), "-o", f+".o")...)
		}
		pack(t, at("libtools.a"), at("plain_file_name.o"), at("copies_file_name.o"))
		for _, object := range []func(f string) string{
			func(f string) string { return at(f + ".o") },
			func(f string) string { return at("libtools.a(" + f + ".o)") },
		} {
			im, known := &Image{Path: at("main.o")}, map[string]bool{at("main.c"): true}
			for _, f := range files {
				im.units = append(im.units, unit{path: at(f + ".c"), object: object(f)})
			}
			if got := im.Copies(at("shared.h"), known); got != at("copies_file_name.c") {
				t.Errorf("%v, %s: got %q", options, object("x"), got)
			}
			known[at("copies_file_name.c")] = true
			if got := im.Copies(at("shared.h"), known); got != "" {
				t.Errorf("%v, %s: only the known files have copies, got %q", options, object("x"), got)
			}
		}
	}
}

// pack makes an archive as Apple's tools do: long names are at the start of the files.
func pack(t *testing.T, path string, files ...string) {
	t.Helper()
	out := []byte("!<arch>\n")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(f)
		name += strings.Repeat("\x00", 4-len(name)%4)
		out = fmt.Appendf(out, "%-16s%-12d%-6d%-6d%-8s%-10d`\n%s%s", fmt.Sprintf("#1/%d", len(name)), 0, 0, 0, "100644", len(name)+len(b), name, b)
		if len(out)%2 > 0 {
			out = append(out, '\n')
		}
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}
