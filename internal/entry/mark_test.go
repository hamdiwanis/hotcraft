package entry

import (
	"bytes"
	"testing"
)

func TestMarked(t *testing.T) {
	const to, stub, mark = 0x7000001000, 0x7000101000, 0x7000201043
	for arch, want := range map[string]string{
		"amd64": "80 3d 3c 00 10 00 00 0f 85 f3 ff ef ff c6 05 2f 00 10 00 01 e9 e7 ff ef ff",
		"arm64": "10 08 00 90 11 0e 41 39 71 00 00 35 31 00 80 52 11 0e 01 39 fb ff fb 17",
	} {
		if got, err := Marked(arch, to, stub, mark); err != nil || !bytes.Equal(got, code(t, want)) {
			t.Errorf("%s: %v\ngot  % x\nwant %s", arch, err, got, want)
		}
		if _, err := Marked(arch, to, stub, stub+1<<33); err == nil {
			t.Errorf("%s: a mark out of reach", arch)
		}
		if _, err := Marked(arch, stub+1<<33, stub, mark); err == nil {
			t.Errorf("%s: a function out of reach", arch)
		}
	}
}
