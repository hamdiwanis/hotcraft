package pause

import (
	"bytes"
	"encoding/binary"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"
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

const unknown = `
#include <stdio.h>
#include <unistd.h>
void waits(void) {
	for (;;) pause();
}
__asm__(".text\n.type odd, %function\nodd:\n\tmov x9, sp\n\tstp x29, x30, [x9, #-64]!\n\tmov sp, x9\n\tmov x29, sp\n\tbl waits\n\tldp x29, x30, [sp], #64\n\tret\n.size odd, .-odd\n");
void odd(void);
__attribute__((noinline)) int calls(int n) {
	volatile int much[20] = {n};
	odd();
	return much[n];
}
int main(void) {
	printf("%p\n%p\n", (void *)calls, (void *)main);
	fflush(stdout);
	return calls(0);
}
`

// TestUnknownFrame looks for the callers of a function that has no unwind table and
// an odd way to make its frame, so that nothing says where its caller's begins.
func TestUnknownFrame(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skip("elsewhere, a caller's frame begins right above the return address")
	}
	cmd, out, _ := compileWith(t, unknown)
	p := New(cmd.Process.Pid, 0)
	defer p.Close()
	var at [2]uint64
	for i := range at {
		out.Scan()
		at[i], _ = strconv.ParseUint(out.Text(), 0, 64)
	}
	time.Sleep(patience() / 250)
	stacks, err := p.Stacks(nil)
	if errors.Is(err, ErrUnavailable) {
		t.Skip(err)
	} else if err != nil || len(stacks) != 1 {
		t.Fatal(stacks, err)
	}
	var found []uint64
	for _, pc := range stacks[0].At {
		for _, from := range at {
			if pc > from && pc < from+128 {
				found = append(found, from)
			}
		}
	}
	if !slices.Equal(found, at[:]) {
		t.Errorf("it is in calls of %#x, want %#x: %+v", found, at, stacks)
	}
}
