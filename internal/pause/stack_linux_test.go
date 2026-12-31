package pause

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"slices"
	"testing"
)

// Made-up stacks of a thread that waits in a library, called by a loop in
// main that never returns.
func TestWalk(t *testing.T) {
	call := []byte{0, 0, 0, 0xe8, 0, 0, 0, 0} // call rel32
	signature := uint64(0)
	if runtime.GOARCH == "arm64" {
		call = []byte{0, 0, 0, 0, 0, 0, 0, 0x94} // bl
		signature = 0x2a << 48
	}
	// Every address in the code that is a multiple of 8 follows a call.
	code := bytes.Repeat(call, 0x300)
	const (
		sp                      = 0x10000
		stale, sleep, inMain    = 0x100, 0x200, 0x300 // in the program
		lib, libStart, notFrame = 0x1100, 0x1200, 0x7777
	)
	at := func(i int) uint64 { return sp + uint64(i)*8 }
	for _, c := range []struct {
		name  string
		fp    uint64
		stack []uint64
		want  []uint64
		not   []uint64
	}{
		{"library with frame pointers", at(3),
			// 0: the library's frame, with an old address in it
			[]uint64{lib, stale, 0, at(6), lib, 0, at(9), sleep, 0, at(12), inMain, 0, 0, libStart, 0, 0},
			[]uint64{sleep, inMain}, []uint64{stale}},
		{"library without, main calls it", at(5),
			[]uint64{lib, 0, 0, inMain, 0, 0, libStart, 0, 0},
			[]uint64{inMain}, nil},
		{"library without, a function calls it", at(5),
			[]uint64{lib, 0, 0, sleep, 0, at(8), inMain, 0, 0, libStart, 0, 0},
			[]uint64{sleep, inMain}, nil},
		{"library uses the register", notFrame,
			[]uint64{lib, 0, at(6), sleep, 0, 0, at(9), inMain, 0, 0, libStart, 0, 0},
			[]uint64{sleep, inMain}, nil},
		{"library uses the register, old address first", notFrame,
			[]uint64{lib, stale, 0, at(7), sleep, 0, 0, at(10), inMain, 0, 0, libStart, 0, 0},
			[]uint64{sleep, inMain}, nil},
		{"only a library's thread", at(2),
			[]uint64{lib, 0, 0, libStart, 0, 0}, nil, []uint64{stale, sleep, inMain}},
	} {
		var b []byte
		for _, v := range c.stack {
			if v != 0 && v < 0x1800 {
				v |= signature
			}
			b = binary.LittleEndian.AppendUint64(b, v)
		}
		w := walker{mem: bytes.NewReader(code), text: []span{{0, 0x1000}}, code: []span{{0, 0x1000}, {0x1000, 0x1800}}, sp: sp, stack: b}
		got := w.walk(lib, c.fp, 0)
		for _, v := range c.want {
			if !slices.Contains(got, v) {
				t.Errorf("%s: %#x is missing: %#x", c.name, v, got)
			}
		}
		for _, v := range c.not {
			if slices.Contains(got, v) {
				t.Errorf("%s: %#x isn't running: %#x", c.name, v, got)
			}
		}
		if !slices.Contains(w.walk(lib, c.fp, stale), stale) {
			t.Errorf("%s: the function whose address is in a register is missing", c.name)
		}
	}
}
