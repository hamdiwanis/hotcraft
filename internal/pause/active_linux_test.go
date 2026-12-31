package pause

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"testing"
)

// Made-up stacks, some with a return address into old code.
func TestActive(t *testing.T) {
	call := []byte{0, 0, 0, 0xe8, 0, 0, 0, 0} // call rel32
	signature := uint64(0)
	if runtime.GOARCH == "arm64" {
		call = []byte{0, 0, 0, 0, 0, 0, 0, 0x94} // bl
		signature = 0x2a << 48
	}
	code := bytes.Repeat(call, 0x300) // every multiple of 8 follows a call
	const (
		sp                  = 0x10000
		old, one, two, main = 0x100, 0x200, 0x300, 0x400 // in the program
		lib, start          = 0x1100, 0x1200
	)
	at := func(i int) uint64 { return sp + uint64(i)*8 }
	for _, c := range []struct {
		name  string
		exact bool
		fp    uint64
		stack []uint64
		want  int
	}{
		{"an old address between frames", true, at(0), []uint64{at(3), one, old, at(6), two, old, 0, start, 0}, -1},
		{"old code below", true, at(0), []uint64{at(3), one, 0, at(6), old, 0, 0, start, 0}, 0},
		{"old code called this", true, at(0), []uint64{at(3), old, 0, at(6), two, 0, 0, start, 0}, 0},
		{"behind a library", true, at(0), []uint64{at(3), lib, 0, 0, 0, old, 0, 0, 0}, 0},
		{"before the first frame", false, at(3), []uint64{lib, old, 0, at(6), one, 0, 0, start, 0}, 0},
		{"no old code before the first frame", false, at(3), []uint64{lib, 0, 0, at(6), one, old, 0, start, 0}, -1},
		{"no frame pointer", false, 0x7777, []uint64{lib, 0, at(6), two, 0, 0, 0, old, 0}, 0},
		{"before main", true, at(0), []uint64{at(3), one, 0, at(6), two, 0, at(9), main, 0, 0, start, old, 0}, -1},
		{"only libraries", false, 0x7777, []uint64{lib, 0, 0, start, 0}, -1},
	} {
		var b []byte
		for _, v := range c.stack {
			if v != 0 && v < 0x1800 {
				v |= signature
			}
			b = binary.LittleEndian.AppendUint64(b, v)
		}
		w := walker{mem: bytes.NewReader(code), text: []span{{0, 0x1000}}, code: []span{{0, 0x1000}, {0x1000, 0x1800}}, sp: sp, stack: b}
		if got := w.active([][2]uint64{{0xf0, 0x110}}, [][2]uint64{{0x1f0, 0x210}, {0x2f0, 0x310}, {0x3f0, 0x410}}, [][2]uint64{{0x3f0, 0x410}}, c.fp, 0, c.exact); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
		if got := w.active([][2]uint64{{0xf0, 0x110}}, nil, nil, c.fp, old, c.exact); got != 0 {
			t.Errorf("%s: the caller that is only in a register is missing", c.name)
		}
	}
}
