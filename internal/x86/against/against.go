// Package against is for tests. It compares another decoder with package x86.
package against

import (
	"debug/elf"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Libc compares the length of each instruction of the system's C library.
// length returns false for one that the other decoder refuses.
func Libc(t *testing.T, length func(b []byte) (int, bool)) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the C library of this system isn't x86-64 ELF")
	}
	path, err := exec.Command("cc", "-print-file-name=libc.so.6").Output()
	if err != nil {
		t.Fatal(err)
	}
	f, err := elf.Open(strings.TrimSpace(string(path)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	code, err := f.Section(".text").Data()
	if err != nil {
		t.Fatal(err)
	}
	all, unknown, refused, wrong := 0, 0, 0, 0
	for at := 0; at+16 <= len(code); all++ {
		b := code[at : at+16]
		in, ok := x86.Decode(b)
		if !ok {
			unknown++
			at++
			continue
		}
		at += in.Len
		if n, ok := length(b); !ok {
			refused++
		} else if n != in.Len {
			if wrong++; wrong <= 20 {
				t.Errorf("% x: %d bytes, but package x86 says %d", b, n, in.Len)
			}
		}
	}
	t.Logf("%d instructions: package x86 doesn't know %d, the other refuses %d and has another length for %d", all, unknown, refused, wrong)
	if all < 100000 || unknown > all/1000 || refused > all/20 {
		t.Error("too few were compared")
	}
}
