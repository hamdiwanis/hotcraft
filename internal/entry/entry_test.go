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

func TestDecode(t *testing.T) {
	for _, in := range []string{
		"55", "41 54", "f3 0f 1e fa", "48 89 e5", "48 83 ec 10", "48 81 ec 80 00 00 00", "48 89 7d f8", "89 bd 6c ff ff ff",
		"f3 0f 11 45 fc", "f2 0f 11 04 24", "66 0f d6 44 24 08", "66 0f ef c0", "0f b6 45 fb", "0f 29 85 70 ff ff ff",
		"8b 05 10 20 00 00", "48 8d 05 10 20 00 00", "c7 45 fc 01 00 00 00", "66 c7 45 fc 01 00", "c6 05 10 20 00 00 01",
		"48 c7 05 10 20 00 00 01 00 00 00", "48 b8 01 02 03 04 05 06 07 08", "b8 01 00 00 00", "66 b8 01 00", "31 c0", "84 c0",
		"74 05", "0f 84 10 00 00 00", "eb fe", "e8 10 00 00 00", "66 66 48 e8 10 00 00 00", "f2 e9 10 00 00 00", "c3", "f3 c3", "c2 08 00",
		"f6 45 fc 01", "f6 5d fc", "f7 45 fc 01 00 00 00", "f7 7d fc", "f7 c7 01 00 00 00", "66 2e 0f 1f 84 00 00 00 00 00",
		"64 48 8b 04 25 28 00 00 00", "48 a1 01 02 03 04 05 06 07 08", "0f ba e0 07", "66 0f 3a 0f c1 08", "66 0f 38 00 c1", "d9 6d fe",
		"c5 fa 11 45 fc", "c4 e3 7d 19 45 f0 01", "c5 f8 77", "62 f1 7c 48 29 45 f0", "f0 48 0f b1 0f", "c8 10 00 00", "68 01 00 00 00", "6a 01",
	} {
		b := code(t, in)
		if in2, ok := decode(append(b, 0x90, 0x90)); !ok || in2.n != len(b) {
			t.Errorf("%s: length %d, %v", in, in2.n, ok)
		}
		if _, ok := decode(b[:len(b)-1]); ok && len(b) > 1 {
			t.Errorf("%s: cut off, but known", in)
		}
	}
	for _, in := range []string{"06", "0f 04", "82 00 00"} {
		if _, ok := decode(code(t, in)); ok {
			t.Errorf("%s is known", in)
		}
	}
}

func TestLoops(t *testing.T) {
	for in, want := range map[string]bool{
		"55 48 89 e5 e8 00 00 00 00 eb f9":             true,
		"55 48 89 e5 e8 00 00 00 00 90 eb f9":          false,
		"55 48 89 e5 e8 00 00 00 00 e9 f1 ff ff ff":    false, // to its very start
		"55 48 89 e5 e8 00 00 00 00 0f 85 f5 ff ff ff": true,
		"55 48 89 e5 48 83 ec 10 48 89 7d f8":          false, // 7d f8 alone would be a branch to byte 4
		"06 55 48 89 e5 eb fd":                         true,  // the first byte isn't known
	} {
		if Loops("amd64", code(t, in)) != want {
			t.Errorf("%s: want %v", in, want)
		}
	}
	if Loops("arm64", code(t, "fe ff ff 17")) {
		t.Error("a jump on arm64 is one instruction")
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
		got, err := Counted(c.arch, code(t, c.in), at, stub, counter)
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
	if _, err := Counted("amd64", code(t, "f3 0f 1e fa 55"), at, at+1<<32, counter); err == nil {
		t.Error("a stub out of reach")
	}
	if got, err := CountedJump("amd64", at, stub, counter); err != nil || !bytes.Equal(got[8:], code(t, "e9 f3 ff ef ff")) {
		t.Errorf("% x, %v", got, err)
	}
}
