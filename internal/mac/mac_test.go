package mac

import (
	"bytes"
	"debug/macho"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestNames(t *testing.T) {
	clang, err := exec.LookPath("clang")
	if err != nil {
		t.Skip("only clang compiles for a Mac")
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.s"), filepath.Join(dir, "a.o")
	const code = ".globl _f\n_f: ret\n_loop.count: ret\n__two.x: ret\nplain.x: ret\n\"_a b.c\": ret\n_.str: ret\n"
	if err := os.WriteFile(in, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(clang, "-target", "arm64-apple-macos13", "-c", in, "-o", out).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, open := range []func() (*macho.File, error){func() (*macho.File, error) { return NewFile(bytes.NewReader(b)) }, func() (*macho.File, error) { return Open(out) }} {
		m, err := open()
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, s := range m.Symtab.Syms {
			names = append(names, s.Name)
		}
		for _, n := range []string{"_f", "_loop.count", "__two.x", "plain.x", "_a b.c", "_.str"} {
			if !slices.Contains(names, n) {
				t.Errorf("no %s in %q", n, names)
			}
		}
	}
	if _, err := Open(in); err == nil {
		t.Error("a source file is no Mach-O file")
	}
}
