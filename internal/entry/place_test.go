package entry

import (
	"bytes"
	"testing"
)

func TestPush(t *testing.T) {
	for in, want := range map[string]int{
		"55 48 89 e5 5d c3":                   0,
		"55 48 8b ec 5d c3":                   0,
		"f3 0f 1e fa 55 48 89 e5 90 5d c3":    4,
		"f3 0f 1e fa 48 83 ec 08 90 5d c3 c3": -1,
		"53 48 89 fb 90 90 90 90":             -1,
		"55 48 89 e5 5d":                      -1,
	} {
		if got := Push(code(t, in)); got != want {
			t.Errorf("%s: %d, want %d", in, got, want)
		}
	}
}

func TestInto(t *testing.T) {
	loop := code(t, "f3 0f 1e fa 55 48 89 e5 e8 00 00 00 00 eb f9")
	if !Into(loop, 8, 9) || Into(loop, 1, 8) || Into(loop, 9, 13) {
		t.Error("the loop goes back to byte 8")
	}
}

func TestHeal(t *testing.T) {
	old := code(t, "55 48 89 e5 8b 05 00 00 00 00 5d c3")
	for in, want := range map[string]string{
		"55 48 89 e5 cc 05 11 cc cc 00 5d c3": "55 48 89 e5 8b 05 11 cc cc 00 5d c3",
		"cc 48 89 e5 8b 05 11 22 33 00 cc c3": "55 48 89 e5 8b 05 11 22 33 00 5d c3",
		"55 cc 89 e5 8b 05 11 22 33 00 5d c3": "55 48 89 e5 8b 05 11 22 33 00 5d c3",
	} {
		b := code(t, in)
		if Heal(b, old); !bytes.Equal(b, code(t, want)) {
			t.Errorf("%s: % x", in, b)
		}
	}
	Heal(code(t, "cc cc"), nil)
}
