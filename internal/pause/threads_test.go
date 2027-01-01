package pause

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"testing"
)

type memory map[uint64][]byte

func (m memory) ReadAt(b []byte, at int64) (int, error) {
	for from, v := range m {
		if i := uint64(at) - from; i < uint64(len(v)) {
			return copy(b, v[i:]), nil
		}
	}
	return 0, fmt.Errorf("nothing at %#x", at)
}

func words(v ...uint64) (b []byte) {
	for _, w := range v {
		b = binary.LittleEndian.AppendUint64(b, w)
	}
	return b
}

func TestCalls(t *testing.T) {
	call, start := []byte{0, 0, 0, 0xe8, 0, 0, 0, 0}, []byte{0x55, 0x48, 0x89, 0xe5}
	if runtime.GOARCH == "arm64" {
		call, start = []byte{0, 0, 0, 0, 0, 0, 0, 0x94}, []byte{0xfd, 0x7b, 0xbf, 0xa9, 0xfd, 0x03, 0x00, 0x91}
	}
	// Every address in the code that is a multiple of 8 follows a call.
	code := bytes.Repeat(call, 0x300)
	names := map[uint64]string{0x200: "tick", 0x300: "run", 0x400: "main", 0x500: "deep"}
	for at := range names {
		copy(code[at:], start)
	}
	copy(code[0x500:], []byte{0xfd, 0x7b, 0xbd, 0xa9, 0xfd, 0x03, 0x00, 0x91}) // stp x29, x30, [sp, #-48]!
	const (
		sp                        = 0x10000
		inTick, inRun, inMain     = 0x240, 0x340, 0x440
		inDeep                    = 0x540
		other, lib, lib2, handler = 0x600, 0x1100, 0x1200, 0x1204
	)
	c := Functions{Mem: memory{0: code}}
	c.Plain = func(pc uint64) uint64 {
		if names[pc&^0xff] != "" {
			return pc &^ 0xff
		}
		return 0
	}
	c.Other = func(pc uint64) bool { return pc&^0xff == other }
	c.Main = func(pc uint64) bool { return names[pc&^0xff] == "main" }
	at := func(i int) uint64 { return sp + uint64(i)*8 }
	type walk struct {
		name   string
		pc, fp uint64
		stack  []uint64
		want   string // the functions, with the words where a frame's library part, its own and its end are
		link   uint64
	}
	walks := []walk{
		{"in the program", inTick, at(1),
			[]uint64{0, at(4), inRun, 0, at(7), inMain, 0, 0, lib, 0, 0},
			"tick 0 0 3, run 3 3 6, main 6 6 9", 0},
		{"with old addresses above main", inTick, at(1),
			[]uint64{0, at(4), inMain, 0, 0x7777, lib, inRun, other + 8, 0},
			"tick 0 0 3, main 3 3 6", 0},
		{"main, of a program that calls it", inMain, at(1),
			[]uint64{0, at(4), inRun, 0, at(7), inMain, 0, 0, lib, 0},
			"main 0 0 3, run 3 3 6, main 6 6 9", 0},
		{"in a library that main called", lib, at(5),
			[]uint64{0, 0, inMain, 0, 0, 0, lib2, 0, 0},
			"main 0 2 7", 0},
		{"with an old address below", lib, at(6),
			[]uint64{0, inTick, 0, inMain, 0, 0, 0, lib2, 0, 0},
			"tick+main 0 1 8", 0},
		{"library with frame pointers", lib, at(1),
			[]uint64{0, at(4), lib2, 0, at(8), inRun, 0, 0, at(10), inMain, 0, lib, 0},
			"run 0 6 10, main 10 10 12", 0},
		{"library uses the register", lib, 0x7777,
			[]uint64{0, 0, at(6), 0, inRun, 0, at(9), inMain, 0, 0, lib2, 0},
			"run 0 4 8, main 8 8 11", 0},
		{"a library called a function", inTick, at(1),
			[]uint64{0, at(6), lib, 0, inMain, 0, 0, lib2, 0, 0},
			"tick 0 0 3, main 3 4 8", 0},
		{"a library has main's address", lib, at(1),
			[]uint64{0, at(5), lib2, 0x400, 0, at(8), inRun, 0, at(11), inMain, 0, 0, lib, 0},
			"run 0 3 7, run 7 7 10, main 10 10 13", 0},
		{"a call at the end of main", inTick, at(1),
			[]uint64{0, at(4), 0x500, 0, at(7), lib, 0, 0, lib, 0},
			"tick 0 0 3, main 3 3 6", 0},
		{"only a library", lib, at(2), []uint64{0, 0, 0, lib2, 0}, "", 0},
		{"code that may keep no frame pointer", lib, at(4), []uint64{0, other + 8, inMain, 0, 0, lib2, 0}, "?", 0},
		{"in such code", other + 8, at(1), []uint64{0, 0, lib2, 0}, "?", 0},
		{"a signal handler", inTick, at(1), []uint64{0, at(4), handler, 0, at(7), inMain, 0, 0, lib, 0}, "?", 0},
		{"a frame that isn't found counts as its caller's", lib, 0x7777,
			[]uint64{0, 0, inRun, 0, 0, at(9), inMain, 0, 0, 0, lib2, 0},
			"run+main 0 2 11", 0},
		{"no frame is found", lib, 0x7777, []uint64{0, 0, inMain, 0, 0, lib2, 0}, "?", 0},
		{"no thread", 0, 0, []uint64{0, 0}, "?", 0},
	}
	if runtime.GOARCH == "arm64" {
		walks = append(walks,
			walk{"variables above the frame pointer", inDeep, at(1),
				[]uint64{0, at(7), inMain, 1, 2, 3, 4, at(10), lib, 0},
				"deep 0 0 7, main 7 7 9", 0},
			walk{"such a call between others", inTick, at(1),
				[]uint64{0, at(3), inDeep, at(10), inMain, 1, 2, 3, 4, 0, at(13), lib, 0, 0},
				"tick 0 0 3, deep 3 3 9, main 9 9 12", 0},
			walk{"a library that it called", lib, at(3),
				[]uint64{0, inDeep, 0, at(10), inMain, 1, 2, 3, 4, 0, at(13), lib, 0, 0},
				"deep 0 1 9, main 9 9 12", 0},
			walk{"where it can't be told whose they are", lib, at(4),
				[]uint64{0, inDeep, inTick, 0, at(10), inMain, 1, 2, 3, 4, at(13), lib, 0, 0}, "?", 0},
			walk{"a library function that puts nothing on the stack", lib, at(1),
				[]uint64{0, at(7), inRun, 1, 2, 3, 4, at(10), inMain, 0, at(12), lib, 0, 0},
				"deep 0 0 7, run 7 7 9, main 9 9 12", inDeep},
			walk{"one that has saved the address", lib, at(1),
				[]uint64{0, at(3), inRun, at(6), inMain, 0, at(8), lib, 0, 0},
				"run 0 3 5, main 5 5 8", inRun},
			walk{"one that uses the register", lib, 0x7777,
				[]uint64{0, 0, at(5), 0, inMain, at(7), lib, 0, 0}, "?", inRun},
			walk{"one that code without frame pointers called", lib, at(1),
				[]uint64{0, at(4), inMain, 0, at(6), lib, 0, 0}, "?", other + 8},
			walk{"with an old address above", lib, at(1),
				[]uint64{0, at(7), inRun, 1, inDeep, 3, 4, at(10), inMain, 0, at(12), lib, 0, 0},
				"deep 0 0 7, run 7 7 9, main 9 9 12", inDeep},
			walk{"with one below, which may be old", lib, at(3),
				[]uint64{0, inDeep, 0, at(10), inMain, 1, 2, 3, 4, 0, at(13), lib, 0, 0}, "?", inDeep})
	}
	for _, v := range walks {
		th := Thread{PC: v.pc, SP: sp, FP: v.fp, Link: v.link, From: sp, Stack: words(v.stack...)}
		if v.pc == 0 {
			th.SP = 0
		}
		frames, ok := th.Calls(c)
		var got string
		for i, f := range frames {
			if i > 0 {
				got += ", "
			}
			for j, pc := range f.PC {
				if j > 0 {
					got += "+"
				}
				got += names[(pc-1)&^0xff]
			}
			got += fmt.Sprintf(" %d %d %d", (f.Below-sp)/8, (f.From-sp)/8, (f.To-sp)/8)
		}
		if !ok {
			got = "?"
		}
		if got != v.want {
			t.Errorf("%s: %q, want %q", v.name, got, v.want)
		}
	}
}

// A thread is in a library that run called, which has old addresses on the stack.
func TestReal(t *testing.T) {
	const inRun, inMain, inTick, lib = 0x340, 0x440, 0x240, 0x1100
	kept := map[uint64]Kept{
		0x1040: {PC: lib, FP: 0x1030},
		0x1100: {PC: inRun, FP: 0x10e0, SP: 0x1050},
		0x1200: {PC: inMain, FP: 0x11e0, SP: 0x1100},
	}
	run, main := Call{From: 0x1050, To: 0x1100, FP: 0x10e0, PC: []uint64{inRun}}, Call{From: 0x1100, To: 0x1200, FP: 0x11e0, PC: []uint64{inMain}}
	for name, c := range map[string]struct {
		calls []Call
		kept  map[uint64]Kept
		want  []Call
	}{
		"as it is":                       {[]Call{run, main}, kept, []Call{run, main}},
		"an old address in the library":  {[]Call{{From: 0x1010, To: 0x1040, FP: 0x1030, PC: []uint64{inTick}}, run, main}, kept, []Call{run, main}},
		"two that it can be":             {[]Call{{From: 0x1020, To: 0x1100, FP: 0x10e0, PC: []uint64{inTick, inRun}, At: []uint64{0x1020, 0x1048}}, main}, kept, []Call{run, main}},
		"the library has more below it":  {[]Call{{From: 0x1040, To: 0x1100, FP: 0x10e0, PC: []uint64{inRun}}, main}, kept, []Call{run, main}},
		"its frame ends elsewhere":       {[]Call{{From: 0x1050, To: 0x10f0, FP: 0x10e0, PC: []uint64{inRun}}, main}, kept, []Call{{From: 0x1050, To: 0x10f0, FP: 0x10e0, PC: []uint64{inRun}}, main}},
		"the tables don't tell the rest": {[]Call{run, main}, map[uint64]Kept{0x1040: kept[0x1040]}, []Call{run, main}},
		"no tables":                      {[]Call{run, main}, nil, []Call{run, main}},
		"the thread is in run":           {[]Call{{From: 0xf80, To: 0x1100, FP: 0x10e0, PC: []uint64{inRun}}}, map[uint64]Kept{0x1100: {PC: inRun, FP: 0x10e0}}, []Call{{From: 0xf80, To: 0x1100, FP: 0x10e0, PC: []uint64{inRun}}}},
	} {
		if got := Real(c.calls, c.kept); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %x, want %x", name, got, c.want)
		}
	}
}

func TestMissing(t *testing.T) {
	const inRun, inMain, other, lib = 0x340, 0x440, 0x600, 0x1100
	c := Functions{Other: func(pc uint64) bool { return pc&^0xff == other }, Main: func(pc uint64) bool { return pc&^0xff == 0x400 },
		Plain: func(pc uint64) uint64 {
			if at := pc &^ 0xff; at == 0x300 || at == 0x400 {
				return at
			}
			return 0
		}}
	run, main := Call{To: 0x1100, FP: 0x10e0, PC: []uint64{inRun}}, Call{From: 0x1100, To: 0x1200, FP: 0x11e0, PC: []uint64{inMain}}
	both := Call{To: 0x1200, FP: 0x11e0, PC: []uint64{inRun, inMain}}
	kept := func(more uint64, k Kept) map[uint64]Kept {
		return map[uint64]Kept{0x1040: {PC: lib, FP: 0x1030}, 0x1100: {PC: inRun, FP: 0x10e0, SP: 0x1050}, 0x1200: {PC: inMain, FP: 0x11e0, SP: 0x1100}, more: k}
	}
	for name, v := range map[string]struct {
		calls []Call
		kept  map[uint64]Kept
		want  bool
	}{
		"all":                         {[]Call{run, main}, kept(0x1300, Kept{PC: lib, SP: 0x1200}), false},
		"no tables":                   {[]Call{run, main}, nil, false},
		"none of the program":         {nil, map[uint64]Kept{0x1040: {PC: lib}}, false},
		"what called main":            {[]Call{run, main}, kept(0x1300, Kept{PC: other + 8, SP: 0x1200}), false},
		"the latest":                  {[]Call{main}, kept(0x1300, Kept{PC: lib, SP: 0x1200}), true},
		"the first":                   {[]Call{run}, kept(0x1300, Kept{PC: lib, SP: 0x1200}), true},
		"one of two calls of run":     {[]Call{run, main}, kept(0x1180, Kept{PC: inRun, FP: 0x1160, SP: 0x1100}), true},
		"code without frame pointers": {[]Call{run, main}, kept(0x1080, Kept{PC: other + 8, SP: 0x1040}), true},
		"run and main look like one":  {Real([]Call{both}, kept(0x1300, Kept{PC: lib, SP: 0x1200})), kept(0x1300, Kept{PC: lib, SP: 0x1200}), true},
	} {
		if got := c.Missing(v.calls, v.kept); got != v.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// The unwind tables tell the calls, also where old addresses would hide them.
func TestKnown(t *testing.T) {
	const tick, run, other, lib = 0x200, 0x300, 0x600, 0x1100
	code := memory{0: make([]byte, 0x700)}
	for _, at := range []int{tick, run} {
		copy(code[0][at:], words(0xe5894855)) // push rbp; mov rbp, rsp
		if runtime.GOARCH == "arm64" {
			copy(code[0][at:], words(0x910003fda9bf7bfd)) // stp x29, x30, [sp, #-16]!; mov x29, sp
		}
	}
	c := Functions{Mem: code, Other: func(pc uint64) bool { return pc&^0xff == other }, Plain: func(pc uint64) uint64 {
		if at := pc &^ 0xff; at == tick || at == run {
			return at
		}
		return 0
	}}
	const inTick, inRun = tick + 0x40, run + 0x40
	first := Call{Below: 0x1000, From: 0x1000, To: 0x1060, FP: 0x1050, PC: []uint64{inTick}}
	for name, v := range map[string]struct {
		pc   uint64
		kept map[uint64]Kept
		want []Call
		ok   bool
	}{
		"in the program": {inTick, map[uint64]Kept{0x1060: {PC: inTick, FP: 0x1050}, 0x10a0: {PC: inRun, FP: 0x1090, SP: 0x1060}, 0x1100: {PC: lib, SP: 0x10a0}},
			[]Call{first, {Below: 0x1060, From: 0x1060, To: 0x10a0, FP: 0x1090, PC: []uint64{inRun}}}, true},
		"in a library, with data above its frame pointer": {lib, map[uint64]Kept{0x1040: {PC: lib, FP: 0x1010}, 0x10a0: {PC: inRun, FP: 0x1090, SP: 0x1060}},
			[]Call{{Below: 0x1040, From: 0x1060, To: 0x10a0, FP: 0x1090, PC: []uint64{inRun}}}, true},
		"a call at the end of run":       {lib, map[uint64]Kept{0x10a0: {PC: run + 0x100, FP: 0x1090, SP: 0x1040}}, []Call{{Below: 0x1000, From: 0x1040, To: 0x10a0, FP: 0x1090, PC: []uint64{run + 0x100}}}, true},
		"only a library":                 {lib, map[uint64]Kept{0x1040: {PC: lib}}, nil, true},
		"at the start of a function":     {tick, map[uint64]Kept{0x10a0: {PC: inRun, FP: 0x1090, SP: 0x1060}}, nil, false},
		"code without frame pointers":    {inTick, map[uint64]Kept{0x1060: {PC: inTick, FP: 0x1050}, 0x10a0: {PC: other + 8, SP: 0x1060}}, nil, false},
		"in such code, without a frame":  {other + 8, map[uint64]Kept{0x10a0: {PC: inRun, FP: 0x1090, SP: 0x1060}}, nil, false},
		"a call at the end of such code": {lib, map[uint64]Kept{0x10a0: {PC: other + 0x100, SP: 0x1060}}, nil, false},
	} {
		th := Thread{PC: v.pc, SP: 0x1000, From: 0x1000}
		if got, ok := th.Known(c, v.kept); ok != v.ok || !reflect.DeepEqual(got, v.want) {
			t.Errorf("%s: %x, %v, want %x", name, got, ok, v.want)
		}
	}
}

func TestThreadPointers(t *testing.T) {
	th := Thread{Regs: []uint64{1, 0x5008}, From: 0x1000, Low: 0x800, Stack: words(0x5000, 0x4fff, 0x5010, 0x500f)}
	want := [][2]uint64{{0, 0x5008}, {0x1000, 0x5000}, {0x1018, 0x500f}}
	if got := th.Pointers([][2]uint64{{0x5000, 0x5010}}); !slices.Equal(got, want) {
		t.Errorf("%x, want %x", got, want)
	}
	th = Thread{Regs: []uint64{0xfffb<<48 | 0x5008}, From: 0x1000, Stack: append([]byte{1, 2, 3}, words(0x5001, 1<<63|0x5002)...)}
	want = [][2]uint64{{0, 0x5008}, {0x1003, 0x5001}, {0x100b, 0x5002}}
	if got := th.Pointers([][2]uint64{{0x5000, 0x5010}}); !slices.Equal(got, want) {
		t.Errorf("packed or tagged: %x, want %x", got, want)
	}
	th = Thread{From: 0x1000, Low: 0x800, Stack: words(1, 1, 1, 1)}
	mem := memory{0x900: make([]byte, 0x700)}
	for at, want := range map[uint64]bool{0x1000: true, 0x101f: true, 0x1020: false, 0x900: true, 0x850: false, 0x700: false} {
		if got := th.Has(at, mem); got != want {
			t.Errorf("%#x: %v", at, got)
		}
	}
}

func TestRegisters(t *testing.T) {
	code := map[string]map[string]bool{
		"amd64": {
			"\x55\x48\x89\xe5\x53\x48\x83\xec\x18":                         true,  // push rbx
			"\xf3\x0f\x1e\xfa\x55\x48\x89\xe5\x41\x54\x53":                 true,  // push r12
			"\x55\x48\x89\xe5\x48\x83\xec\x18\x53":                         false, // sub rsp
			"\xe9\x00\x00\x00\x00\x48\x89\xe5\x48\x83\xec\x18":             false, // a jump over endbr64
			"\xe9\x00\x00\x00\x00\x48\x83\xec\x18\x90\x90\x90\x90\x90\x90": true,  // a jump over what tells
		},
		"arm64": {
			"\xfd\x7b\xbd\xa9\xfd\x03\x00\x91\xf3\x0b\x00\xf9": true,  // str x19, [sp, #16]
			"\xfd\x7b\xbd\xa9\xfd\x03\x00\x91\xf3\x53\x01\xa9": true,  // stp x19, x20, [sp, #16]
			"\xfd\x7b\xbd\xa9\xfd\x03\x00\x91\xe0\x0f\x00\xf9": false, // str x0, [sp, #24]
		},
	}
	for b, want := range code[runtime.GOARCH] {
		c := Functions{Plain: func(uint64) uint64 { return 0x1000 }, Mem: memory{0x1000: []byte(b)}}
		if got := c.Registers(0x1004); got != want {
			t.Errorf("% x: %v", b, got)
		}
	}
}
