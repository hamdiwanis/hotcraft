package pause

import (
	"bytes"
	"encoding/binary"
	"math/rand"
	"runtime"
	"strings"
	"testing"
	"time"
)

// tables is the memory of a program: the search table, the general record with
// this beginning, that of the one function, at 0x90, with these instructions,
// and at 0x100 a stack.
func tables(general, instructions string) []byte {
	b := make([]byte, 0x110)
	copy(b, []byte{1, 0x1b, 3, 0x3b})
	binary.LittleEndian.PutUint32(b[8:], 1)
	binary.LittleEndian.PutUint32(b[12:], 0x90)
	binary.LittleEndian.PutUint32(b[16:], 0x40)
	copy(b[0x20:], "\x1c\x00\x00\x00\x00\x00\x00\x00"+general+"\x01\x78\x10\x01\x1b\x0c\x07\x08\x90\x01")
	binary.LittleEndian.PutUint32(b[0x40:], uint32(13+len(instructions)))
	copy(b[0x44:], []byte{0x24, 0, 0, 0, 0x48, 0, 0, 0, 0x20, 0, 0, 0, 0})
	b[0x101] = 0x12
	if n := 0x51 + len(instructions); n > 0x100 {
		b = append(b, make([]byte, n-0x100)...)
	}
	copy(b[0x51:], instructions)
	return b
}

const plain = "\x01zR\x00"

func climb(b []byte, pc uint64) (r Registers, ok bool, err error) {
	r = Registers{stackReg: 0x100, pcReg: pc, 10: 0x1010}
	ok, err = r.Caller(bytes.NewReader(b), 0, pc, false, time.Now().Add(Longest))
	return r, ok, err
}

func TestCaller(t *testing.T) {
	for _, c := range []struct {
		name, general, instructions string
		pc                          uint64
		ok                          bool
		err                         error
		rdi                         uint64
	}{
		{"plain", plain, "", 0x90, true, nil, 0},
		{"version 4", "\x04zR\x00\x08\x00", "", 0x90, true, nil, 0},
		{"a register in another one", plain, "\x09\x05\x0a", 0x90, true, nil, 0x1010},
		{"a register worked out", plain, "\x16\x05\x02\x7a\x01", 0x90, true, nil, 0x1011},
		{"nothing called it", plain, "\x07\x10", 0x90, false, nil, 0},
		{"the return address in a register", plain, "\x09\x10\x0a", 0x90, false, ErrLost, 0},
		{"the return address never saved", plain, "\x08\x10", 0x90, false, ErrLost, 0},
		{"a stack that doesn't go up", plain, "\x0e\x00", 0x90, false, ErrLost, 0},
		{"a signal handler's frame", "\x01zRS\x00", "", 0x90, false, ErrHandler, 0},
		{"something new in the record", "\x01zRX\x00", "", 0x90, false, ErrLost, 0},
		{"a register that there isn't", plain, "\x09\x05\x11", 0x90, false, ErrLost, 0},
		{"one in an expression", plain, "\x16\x05\x02\x81\x01", 0x90, false, ErrLost, 0},
		{"a record that ends too early", plain, "\x09\x05", 0x90, false, ErrLost, 0},
		{"an expression that does", plain, "\x16\x05\x02\x7a", 0x90, false, ErrLost, 0},
		{"code before the function", plain, "", 0x8f, false, ErrLost, 0},
		{"code after it", plain, "", 0xb0, false, ErrLost, 0},
	} {
		r, ok, err := climb(tables(c.general, c.instructions), c.pc)
		if ok != c.ok || err != c.err {
			t.Errorf("%s: %v, %v", c.name, ok, err)
		} else if ok && (r[pcReg] != 0x1200 || r[stackReg] != 0x108 || r[5] != c.rdi) {
			t.Errorf("%s: %x", c.name, r)
		}
	}
}

func TestDamagedTable(t *testing.T) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, _, err := climb(tables(plain, "\x0a\x0a\x0b\x0b"), 0x90); err != nil {
		t.Errorf("rows put aside twice: %v", err)
	}
	b := tables(plain, "")
	binary.LittleEndian.PutUint32(b[8:], 1<<30)
	climb(b, 0x90)
	binary.LittleEndian.PutUint32(b[8:], 1)
	binary.LittleEndian.PutUint32(b[0x40:], 1<<30)
	if _, _, err := climb(b, 0x90); err == nil {
		t.Error("read a record that isn't there")
	}
	runtime.ReadMemStats(&after)
	if n := (after.TotalAlloc - before.TotalAlloc) >> 20; n > 5 {
		t.Errorf("it took %d MiB", n)
	}

	r := rand.New(rand.NewSource(1))
	good := tables(plain, "\x41\x0e\x10\x0a\x0b\x10\x03\x02\x77\x08\x0f\x03\x77\x08\x06\x00")
	var longest time.Duration
	for range 200000 {
		b := bytes.Clone(good)
		for range 1 + r.Intn(4) {
			b[0x10+r.Intn(len(b)-0x10)] = byte(r.Intn(256))
		}
		begun := time.Now()
		climb(b, 0x90)
		longest = max(longest, time.Since(begun))
	}
	if longest > time.Second {
		t.Errorf("one took %v", longest)
	}
}

// TestLongTable has a call for each word of a stack, all by one long record.
func TestLongTable(t *testing.T) {
	b := tables(plain, strings.Repeat("\x2e\x00", 500000))
	stack := uint64(len(b)+15) &^ 15
	b = append(b, make([]byte, stack-uint64(len(b)))...)
	for range 1 << 16 {
		b = binary.LittleEndian.AppendUint64(b, 0x91)
	}
	u := &unwinder{mem: bytes.NewReader(b), loaded: []Frame{{From: 0x90, To: 0xb0, Record: 0x40}}}
	f := frame{pc: 0x90, inner: true}
	f.reg[stackReg] = stack
	done := make(chan error, 1)
	begun := time.Now()
	go func() { done <- u.leaves(f, func(_, _ uint64) bool { return false }) }()
	select {
	case err := <-done:
		if err != ErrLong {
			t.Errorf("got %v after %v, want %v", err, time.Since(begun), ErrLong)
		}
	case <-time.After(Longest + 10*time.Second):
		t.Error("it goes on and on")
	}
}
