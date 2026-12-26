package obj

import (
	"cmp"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// gcc 15 has the values of an initializer list in constants with such names.
// Code at startup that uses more of them than before is another function.
func TestNumberedConstants(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only for ELF")
	}
	const text = `.section .text.start,"ax"
start: .quad C.25.0
.section .text.other,"ax"
other: .quad C.26.1
.section .rodata.C.25.0,"a"
C.25.0: .quad 1
.size C.25.0, 8
.section .rodata.C.26.1,"a"
C.26.1: .quad 2
.size C.26.1, 8
`
	src := filepath.Join(t.TempDir(), "a.s")
	if err := os.WriteFile(src, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(cmp.Or(os.Getenv("CC"), "cc"), "-c", src, "-o", src+".o").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	f, err := Open(src + ".o")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"C.25@start", "C.26@other"} {
		if f.Defs[n] == nil {
			t.Errorf("no %s in %v", n, slices.Sorted(maps.Keys(f.Defs)))
		}
	}
}
