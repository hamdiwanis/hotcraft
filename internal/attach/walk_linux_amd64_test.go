package attach

import (
	"bytes"
	"math/rand"
	"runtime"
	"testing"
)

// tables is the memory of a program: the search table, the general record, and
// that of the one function, at 0x90, with these instructions.
func tables(instructions []byte) []byte {
	b := make([]byte, 0x100+len(instructions))
	copy(b, []byte{1, 0x1b, 3, 0x3b})
	le.PutUint32(b[8:], 1)
	le.PutUint32(b[12:], 0x90)
	le.PutUint32(b[16:], 0x40)
	copy(b[0x28:], []byte{0x14, 0, 0, 0, 0, 0, 0, 0, 1, 'z', 'R', 0, 1, 0x78, 16, 1, 0x1b, 0x0c, 7, 8, 0x90, 1, 0, 0})
	le.PutUint32(b[0x40:], uint32(13+len(instructions)))
	copy(b[0x44:], []byte{0x1c, 0, 0, 0, 0x48, 0, 0, 0, 0x20, 0, 0, 0, 0})
	copy(b[0x51:], instructions)
	return b
}

func up(b []byte) (bool, error) {
	mem := bytes.NewReader(b)
	r := registers{regSP: 0x80, regPC: 0x90}
	return caller(mem, readTable(mem, 0), &r, 0x90)
}

func TestDamagedTable(t *testing.T) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := up(tables([]byte{0x0a, 0x0a, 0x0b, 0x0b})); err != nil {
		t.Errorf("rows put aside twice: %v", err)
	}
	if ok, err := up(tables(bytes.Repeat([]byte{0x0a}, 1<<19))); err == nil {
		t.Errorf("rows put aside without end: %v", ok)
	}
	b := tables(nil)
	le.PutUint32(b[8:], 1<<24)
	if n := len(readTable(bytes.NewReader(b), 0).list); n > 0 {
		t.Errorf("read %d bytes of a table that isn't there", n)
	}
	runtime.ReadMemStats(&after)
	if n := (after.TotalAlloc - before.TotalAlloc) >> 20; n > 5 {
		t.Errorf("it took %d MiB", n)
	}

	r := rand.New(rand.NewSource(1))
	good := tables([]byte{0x41, 0x0e, 16, 0x0a, 0x0b, 0x10, 3, 2, 0x77, 8, 0x0f, 3, 0x77, 8, 6, 0})
	for range 200000 {
		b := bytes.Clone(good)
		for range 1 + r.Intn(4) {
			b[0x10+r.Intn(len(b)-0x10)] = byte(r.Intn(256))
		}
		up(b)
	}
}
