package obj

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"unsafe"
)

func TestLines(t *testing.T) {
	dir := t.TempDir()
	src, out := filepath.Join(dir, "a.s"), filepath.Join(dir, "a.o")
	const code = `	.text
	.globl _f
	.file 1 "a.c"
_f:
	.loc 1 3 1 is_stmt 1
	nop
	nop
	.loc 1 4 2 is_stmt 0
	nop
`
	if err := os.WriteFile(src, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("cc", "-c", src, "-o", out).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	f, err := OpenDebug(out)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := f.Lines()
	if err != nil {
		t.Fatal(err)
	}
	a := f.Defs["_f"].Atom
	if got := lines[a.Addr+a.Size/3*2].String(); got != "a.c:4" || len(lines) != 2 {
		t.Errorf("%s in %v", got, lines)
	}
}

// The relocations of the debug information can take more memory than the code.
func TestPlacesGone(t *testing.T) {
	f, err := Open(compile(t, ".c", "int f(void) { static int n = 1; return n; }\n", "-g").Path)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.places.info)+len(f.places.addr)+len(f.places.table) > 0 || f.places.find != nil {
		t.Error("they are still there")
	}
}

func TestNamesShared(t *testing.T) {
	read := func() string {
		f := compile(t, ".cpp", "inline int twice(int n) { return 2 * n; } int (*p)(int) = twice;\n")
		return def(f, "_Z5twicei").Name
	}
	if a, b := read(), read(); a != b || unsafe.StringData(a) != unsafe.StringData(b) {
		t.Errorf("each file has its own copy of %s", a)
	}
}
