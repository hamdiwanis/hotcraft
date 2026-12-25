package entry

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func code(t *testing.T, text string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(text, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLoopAtStart(t *testing.T) {
	for in, want := range map[string]bool{
		"55 48 89 e5 e8 00 00 00 00 eb f9":             true,
		"55 48 89 e5 e8 00 00 00 00 90 eb f9":          false,
		"55 48 89 e5 e8 00 00 00 00 e9 f1 ff ff ff":    false, // to its very start
		"55 48 89 e5 e8 00 00 00 00 0f 85 f5 ff ff ff": true,
		"55 48 89 e5 48 83 ec 10 48 89 7d f8":          false, // 7d f8 alone would be a branch to byte 4
		"06 55 48 89 e5 eb fd":                         true,  // the first byte isn't known
	} {
		if Into(code(t, in), 1, 5) != want {
			t.Errorf("%s: want %v", in, want)
		}
	}
}

func TestPrefixes(t *testing.T) {
	for in, want := range map[string]int{
		"b8 01 00 00 00 c3":          0,
		"85 ff 74 02 48 89 f0":       1,
		"48 83 ec 08 e8 00 00 00 00": 1,
		"48 83 ec 08 53 90":          0,
		"48 83 ec 08 53":             0,
		"8b 07 48 01 f0 c3":          0,
		"8d 47 01 c3 66":             0,
		"48 83 ec 08 06":             0, // unknown
		"48 83 ec 08 48 89":          0, // cut off
	} {
		if got := Prefixes(code(t, "55 "+in), 1); got != want {
			t.Errorf("%s: %d, want %d", in, got, want)
		}
	}
}

func TestCounted(t *testing.T) {
	const at, stub, counter = 0x7000001000, 0x7000101000, 0x7000201000
	for _, c := range []struct{ arch, in, out string }{
		{"amd64", "f3 0f 1e fa 55 48 89 e5", "f3 0f 1e fa 55 e9 f3 ff ef ff"},
		{"amd64", "55 48 89 e5 8b 05 10 20 00 00 c3", "55 48 89 e5 8b 05 08 20 f0 ff e9 f3 ff ef ff"},
		{"amd64", "55 48 89 e5 c7 05 10 20 00 00 01 00 00 00 c3", "55 48 89 e5 c7 05 08 20 f0 ff 01 00 00 00 e9 f3 ff ef ff"},
		{"amd64", "55 48 89 e5 e8 10 00 00 00", "55 48 89 e5 68 09 10 00 00 c7 44 24 04 70 00 00 00 e9 fb ff ef ff e9 e6 ff ef ff"},
		{"amd64", "55 48 89 e5 eb 05 90", "55 48 89 e5 e9 fa ff ef ff e9 f0 ff ef ff"},
		{"amd64", "55 48 89 e5 74 05 90", ""},
		{"amd64", "cc 48 89 e5 90 90", ""},
		{"amd64", "55 48 89 e5 06 90", ""},
		{"arm64", "ff 83 00 d1", "ff 83 00 d1 fc ff fb 17"},
		{"arm64", "08 01 00 90", "48 00 00 58 fc ff fb 17 00 10 02 00 70 00 00 00"},
		{"arm64", "28 00 00 10", "48 00 00 58 fc ff fb 17 04 10 00 00 70 00 00 00"},
		{"arm64", "ff ff ff 17", "fb ff fb 17"},
		{"arm64", "40 00 00 b4", ""},
		{"arm64", "40 00 00 58", ""},
		{"arm64", "00 00 20 d4", ""},
	} {
		got, err := Counted(c.arch, code(t, c.in), 5, at, stub, counter)
		if c.out == "" {
			if err == nil {
				t.Errorf("%s: want an error, got % x", c.in, got)
			}
			continue
		}
		head := "f0 48 ff 05 f8 ff 0f 00"
		if c.arch == "arm64" {
			head = "10 08 00 90 11 02 40 f9 31 06 00 91 11 02 00 f9"
		}
		if want := code(t, head+c.out); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: %v\ngot  % x\nwant % x", c.in, err, got, want)
		}
	}
	if _, err := Counted("amd64", code(t, "f3 0f 1e fa 55"), 5, at, at+1<<32, counter); err == nil {
		t.Error("a stub out of reach")
	}
	long := code(t, "55 48 89 e5 90 48 83 ec 10 c3")
	if got, err := Counted("amd64", long, 6, at, stub, counter); err != nil || !bytes.Equal(got[8:], code(t, "55 48 89 e5 90 48 83 ec 10 e9 f3 ff ef ff")) {
		t.Errorf("a jump behind the first instruction: % x, %v", got, err)
	}
	if got, err := CountedJump("amd64", at, stub, counter); err != nil || !bytes.Equal(got[8:], code(t, "e9 f3 ff ef ff")) {
		t.Errorf("% x, %v", got, err)
	}
}
