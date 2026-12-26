package session

import (
	"maps"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

func TestSlots(t *testing.T) {
	const region = 0x555540000000
	h := &gates{taken: map[uint64]bool{}}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 20000 {
		end, was := uint64(region+r.IntN(1<<30)-1<<29), byte(r.IntN(256))
		out, ok := h.free(region, end, was, 0)
		if !ok {
			t.Fatalf("%d: no slot for %#x", i, end)
		}
		for j, a := range out {
			third := was
			if j == 1 {
				third = 0xcc
			}
			d := a - end
			if a < region || a+slotSize > region+2*window || a%slotSize != 0 || byte(d>>16) != third || int64(d) != int64(int32(d)) {
				t.Fatalf("%#x with %#x: slot %#x at distance %#x", end, was, a, d)
			}
			if h.taken[a] && !(j == 1 && was == 0xcc) {
				t.Fatalf("slot %#x is taken", a)
			}
			h.taken[a] = true
		}
		if out[0]&^0xff0000 != out[1]&^0xff0000 && int32(out[0]-end)>>24 != int32(out[1]-end)>>24 {
			t.Fatalf("%#x: slots %#x differ in more than one byte", end, out)
		}
	}
}

func TestNear(t *testing.T) {
	regions := []uint64{0x555540000000, 0x7ffff6000000}
	for at, want := range map[uint64]bool{0x555560000000: true, 0x555520000000: true, 0x5555c0000000: false, 0x5554c0000000: false, 0x7ffff7000000: true, 0x7ffe00000000: false, 0x401000: false} {
		if (reaches(regions[0], at) || reaches(regions[1], at)) != want {
			t.Errorf("%#x: %v", at, !want)
		}
	}
	if reaches(0, 0x401000) {
		t.Error("there is a region at 0")
	}
}

func TestMirrorFar(t *testing.T) {
	const at = 0x555560000000
	for _, code := range []uint64{at + 0x55000000, at - 0xc0000000} {
		far, near := room{code: code, codeEnd: code + 1<<25}, room{code: at - 1<<26, codeEnd: at - 1<<25}
		for _, h := range []rooms{{all: []room{far}}, {all: []room{far, near}}, {all: []room{near}, spare: far}} {
			s := &Session{running: running{gates: gates{blocks: map[uint64]bool{}, mirrors: map[uint64]uint64{}}}}
			for b := uint64(at-backwards) &^ (block - 1); b < at+1<<30; b += block {
				s.gates.blocks[b] = true
			}
			to, _ := s.mirror(&module{rooms: h}, at-5, func() int { return 0 })
			if d := int64(code - to); (to != 0) != (code > at) || to != 0 && d != int64(int32(d)) {
				t.Errorf("%#x can't jump to %#x", to, code)
			}
		}
	}
}

func TestSteps(t *testing.T) {
	s := &Session{running: running{gates: gates{at: map[uint64]*gate{1: {to: [2]uint64{8, 8}}, 2: {to: [2]uint64{16, 24}}, 3: {}}}}}
	p := &link.Patch{Redirects: []link.Redirect{{At: 1, Body: 100}, {At: 2, Body: 200}, {At: 3, Body: 300}, {At: 1, Body: 500, Stub: 1024}, {At: 4, Body: 600, Stub: 2048}}}
	for range 2 {
		for to, want := range map[uint64][]uint64{100: {8}, 200: {16, 24}, 300: nil, 400: nil, 500: {8, 1024, 1032, 1040, 1048}, 600: {2048, 2056, 2064, 2072}} {
			if got := s.steps(p, to); !slices.Equal(got, want) {
				t.Errorf("%d: %v, want %v", to, got, want)
			}
		}
	}
	if s.gates.at[1].to[1] != 8 {
		t.Error("steps changed a gate")
	}
}

func TestOwn(t *testing.T) {
	was := []byte{0x48, 0x89, 0xe5, 0x8b, 0x45}
	with := func(b []byte, i int, v byte) []byte {
		c := append([]byte(nil), b...)
		c[i] = v
		return c
	}
	jump := []byte{0xe9, 0x10, 0x20, 0x8b, 0x02}
	prefixed := &gate{at: 0x1000, was: []byte{0x48, 0x89, 0xe5, 0x90, 0x5d, 0xc3}, to: [2]uint64{0x1006 + 0x2cc9010, 0x1006 + 0x2cccc10}, pop: 1}
	slotted := &gate{at: 0x1000, was: was, to: [2]uint64{0x1005 + 0x28b2010, 0x1005 + 0x2cc2010}, pop: 1}
	hidden := &gate{at: 0x1000, was: was, to: [2]uint64{0x1005 + 0xcc2010, 0x1005 + 0xcc2010}, pop: 1}
	plain, arm := &gate{was: was}, &gate{was: []byte{0xff, 0x43, 0, 0xd1}}
	for i, c := range []struct {
		h        *gate
		now      []byte
		debugged bool
		want     []byte
	}{
		{slotted, jump, false, was},
		{slotted, jump, true, was},
		{slotted, with(jump, 3, 0xcc), true, with(was, 3, 0xcc)},
		{slotted, with(jump, 3, 0xcc), false, was}, // left by a debugger that was killed
		{slotted, with(jump, 0, 0xcc), true, nil},
		{slotted, with(jump, 1, 0xcc), true, nil},
		{slotted, with(jump, 4, 0xcc), true, nil},
		{hidden, []byte{0xe9, 0x10, 0x20, 0xcc, 0}, true, with(was, 3, 0xcc)},
		{prefixed, []byte{0x48, 0xe9, 0x10, 0x90, 0xcc, 2}, false, prefixed.was},
		{prefixed, []byte{0x48, 0xe9, 0x10, 0xcc, 0xcc, 2}, false, prefixed.was},
		{prefixed, []byte{0x48, 0xe9, 0x10, 0x90, 0xcc, 2}, true, nil},
		{prefixed, []byte{0x48, 0xe9, 0x10, 0x90, 0x5d, 2}, false, nil},
		{plain, []byte{0xe9, 0xcc, 0xcc, 0xcc, 0xcc}, false, was},
		{plain, []byte{0xe9, 0xcc, 0xcc, 0xcc, 0xcc}, true, nil},
		{plain, with(jump, 0, 0xcc), false, nil},
		{arm, []byte{0xcc, 0, 0, 0x14}, true, arm.was},
		{arm, brk, true, nil},
	} {
		got, ok := c.h.own(c.now, c.debugged)
		if ok != (c.want != nil) || ok && !slices.Equal(got, c.want) {
			t.Errorf("%d: % x gives % x, %v, want % x", i, c.now, got, ok, c.want)
		}
	}
	if !slices.Equal(was, []byte{0x48, 0x89, 0xe5, 0x8b, 0x45}) {
		t.Error("own changed a gate")
	}
}

// Code that is used again isn't old any more.
func TestReplace(t *testing.T) {
	a, b := &body{span: span{16, 64}, at: 16}, &body{span: span{128, 256}, at: 128}
	f := &replaced{live: a, next: b}
	s := &Session{exe: &module{prog: &link.Program{JumpSize: 5}}, running: running{replaced: map[uint64]*replaced{16: f}, gates: gates{at: map[uint64]*gate{16: {at: 17, was: make([]byte, 5)}}}}}
	s.replace(link.Redirect{At: 16, To: 128, Body: 128}, false)
	if f.live != b || f.to != 128 || len(f.old) != 1 || f.old[0].body != a || a.from != 22 {
		t.Errorf("%+v", f)
	}
	f.next = a
	s.replace(link.Redirect{At: 16}, false)
	if f.live != a || f.to != 16 || len(f.old) != 1 || f.old[0].body != b || a.from != 16 {
		t.Errorf("%+v", f)
	}
}

func TestLook(t *testing.T) {
	was := []byte{0x48, 0x89, 0xe5, 0x8b, 0x45}
	with := func(i int, b byte) []byte {
		c := append([]byte(nil), was...)
		c[i] = b
		return c
	}
	slotted, plain := &gate{was: was, to: [2]uint64{1, 2}, pop: 1}, &gate{was: was}
	arm := &gate{was: []byte{0xff, 0x43, 0, 0xd1}}
	for _, c := range []struct {
		h    *gate
		set  bool
		now  []byte
		slot int
		ok   bool
	}{
		{slotted, false, was, 0, true},
		{slotted, false, with(3, 0xcc), 1, true},
		{slotted, false, with(0, 0xcc), 0, false},
		{slotted, false, with(4, 0xcc), 0, false},
		{plain, false, was, 0, true},
		{plain, false, with(3, 0xcc), 0, false},
		{plain, true, with(0, 0xcc), 0, false},
		{plain, true, []byte{0xe9, 0xcc, 0, 0, 0}, 0, true},
		{arm, false, arm.was, 0, true},
		{arm, false, brk, 0, false},
		{arm, true, []byte{0xcc, 0, 0, 0x14}, 0, true},
		{arm, true, brk, 0, false},
	} {
		c.h.set = c.set
		if slot, ok := c.h.look(c.now); ok != c.ok || ok && slot != c.slot {
			t.Errorf("% x, set %v: slot %d, %v", c.now, c.set, slot, ok)
		}
	}
}

// A library that is loaded where a closed one was has none of its jumps.
func TestForget(t *testing.T) {
	a, b := &gate{to: [2]uint64{8, 16}, pop: 1}, &gate{to: [2]uint64{24, 24}, pop: 1}
	h := &gates{at: map[uint64]*gate{0x1000: a, 0x2000: b}, taken: map[uint64]bool{8: true, 16: true, 24: true}}
	h.forget(func(at uint64) bool { return at < 0x2000 }, true)
	if len(h.at) != 1 || h.at[0x2000] != b || !maps.Equal(h.taken, map[uint64]bool{24: true}) {
		t.Errorf("%+v", h)
	}
}

func TestMirror(t *testing.T) {
	const pie, fixed = 0x555560000000, 0x401000
	for _, c := range []struct {
		at       uint64
		prefixes int
		taken    bool // the first choice
		distance uint32
		used     int
	}{
		{pie, 1, false, 0xcccccccc, 0},
		{pie, 1, true, 0x3ecccccc, 1},
		{fixed, 0, false, 0x3fcccccc, 0},
		{fixed, 1, false, 0x3fcccccc, 1},
		{fixed, 2, false, 0x3fcccccc, 2},
		{fixed, 1, true, 0x3ecccccc, 1},
	} {
		end := c.at + 5
		s, m := &Session{}, &module{rooms: rooms{all: []room{{code: c.at + 0x7e000000, codeEnd: c.at + 0x7e800000}}}}
		if c.at == pie {
			m.rooms.all[0] = room{code: pie + 1<<24, codeEnd: pie + 2<<24}
		}
		h := &s.gates
		h.blocks, h.mirrors = map[uint64]bool{}, map[uint64]uint64{}
		for _, to := range []uint64{end - backwards, end + 0x3ecccccc, end + 0x3fcccccc} {
			at := to &^ (block - 1)
			h.blocks[at], h.blocks[at+block] = true, true
		}
		if c.taken {
			h.mirrors[end-backwards-4] = 1
			h.mirrors[end+uint64(c.prefixes)+0x3fcccccc+4] = 1
		}
		for range 2 {
			to, used := s.mirror(m, c.at, func() int { return c.prefixes })
			if uint32(to-end-uint64(used)) != c.distance || used != c.used {
				t.Errorf("%+v: %#x with %d prefixes", c, to, used)
			}
			if h.mirrors[to] != end+uint64(used) {
				t.Errorf("%+v: %v", c, h.mirrors)
			}
		}
		n := len(h.mirrors)
		if s.gates.forget(func(at uint64) bool { return at == end+uint64(c.used)-1 }, false); len(h.mirrors) != n {
			t.Errorf("%+v: a process can still have the slot", c)
		}
		if s.gates.forget(func(at uint64) bool { return at == end+uint64(c.used)-1 }, true); len(h.mirrors) != n-1 {
			t.Errorf("%+v: the slot is still taken", c)
		}
	}
}

func TestSlotsWithPrefix(t *testing.T) {
	const region, end = 0x555540000000, 0x555560000006
	h := &gates{taken: map[uint64]bool{}}
	n := 0
	for ; ; n++ {
		out, ok := h.free(region, end, 0x90, 1)
		if !ok {
			break
		}
		for i, a := range out {
			if d := uint32(a - end); byte(d>>16) != 0xcc || byte(d>>8) != []byte{0x90, 0xcc}[i] || h.taken[a] || a%slotSize != 0 {
				t.Fatalf("%d: distance %#x", n, d)
			}
			h.taken[a] = true
		}
	}
	if n != 32 {
		t.Errorf("%d slots", n)
	}
}

func TestOpen(t *testing.T) {
	at := uint64(0x401000)
	for _, c := range []struct {
		to       uint64
		prefixes int
		want     []int
	}{
		{at + 5 - backwards, 0, nil},
		{0, 0, []int{1, 2, 3, 4}},
		{0x40000000, 0, []int{4}},
		{0x40000000, 2, []int{6}},
	} {
		if got := slices.Collect(open(at, c.to, c.prefixes)); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestExposed(t *testing.T) {
	h := &gates{}
	h.expose("draw", "a.c:3")
	h.expose("draw", "a.c:4")
	h.expose("step", "")
	if got := h.exposed(); len(got) != 1 || got[0] != "don't set a breakpoint on old lines of draw (a.c:3, a.c:4), step: the program could crash" {
		t.Errorf("%q", got)
	}
	h.expose("draw", "a.c:3")
	if got := h.exposed(); got != nil {
		t.Errorf("again: %q", got)
	}
	for i := range 7 {
		h.expose("f"+strconv.Itoa(i), "")
	}
	if got := h.exposed(); len(got) != 1 || !strings.Contains(got[0], "f3, f4 and 2 more: ") {
		t.Errorf("%q", got)
	}
}

// Which jump a function gets depends on what begins under its last byte.
func TestEnterLines(t *testing.T) {
	const at = 0x401000
	for _, c := range []struct {
		name     string
		code     string
		lines    []uint64
		known    bool
		prefixes int
		told     int
	}{
		{"nothing begins there", "\xb8\x01\x00\x00\x00\xc3\x90\x90", nil, true, 0, 0},
		{"an instruction", "\x48\x83\xec\x08\x31\xc0\xc3\x90", []uint64{0}, true, 1, 0},
		{"only instructions", "\xf3\x0f\x1e\xfa\x90\x90\x90\xc3", []uint64{0, 4}, true, 1, 0},
		{"a line", "\x48\x83\xec\x08\x31\xc0\xc3\x90", []uint64{0, 4}, true, 1, 0},
		{"no debug information", "\x48\x83\xec\x08\x31\xc0\xc3\x90", nil, false, 1, 0},
		{"two lines", "\xf3\x0f\x1e\xfa\x53\x31\xc0\x5b\xc3", []uint64{0, 4, 5}, true, 2, 0},
		{"three lines", "\xf3\x0f\x1e\xfa\x90\x90\x90\xc3", []uint64{0, 4, 5, 6}, true, 0, 1},
		{"something leads there", "\xf3\x0f\x1e\xfa\x53\x31\xc0\x75\xfc\xc3", []uint64{0, 4, 5}, true, 0, 1},
	} {
		code := []byte(c.code)
		f := &obj.File{Defs: map[string]*obj.Sym{"f": {Atom: &obj.Atom{Addr: 1 << 32, Size: uint64(len(code)), Data: code}}}}
		k := &link.Known{Addr: at, Size: uint64(len(code))}
		m := &module{prog: &link.Program{JumpSize: 5, Objects: map[string]*obj.File{"a.c": f}, Globals: map[string]*link.Known{"f": k},
			Read: func(from, n uint64) []byte {
				return code[min(from-at, uint64(len(code))):min(from-at+n, uint64(len(code)))]
			}}}
		m.rooms.all = []room{{code: at + 0x7e000000, codeEnd: at + 0x7e800000}}
		s := &Session{exe: m}
		h := &s.gates
		*h = gates{at: map[uint64]*gate{}, blocks: map[uint64]bool{}, mirrors: map[uint64]uint64{}}
		for b := uint64(0x40000000); b < 0x42000000; b += block {
			h.blocks[b] = true
		}
		if c.known {
			h.source, h.lines = f, map[uint64]obj.Line{}
			for i, off := range c.lines {
				h.lines[1<<32+off] = obj.Line{File: "a.c", N: i + 1}
			}
		}
		g, err := s.enter(m, link.Redirect{At: at, Size: k.Size, Name: "f", Source: "a.c"}, slices.Clone(code))
		if err != nil {
			t.Fatal(err)
		}
		if n := len(g.was) - 5; n != c.prefixes || g.to[0] == 0 || len(h.open) != c.told {
			t.Errorf("%s: %d prefixes to %#x, told %q", c.name, n, g.to[0], h.open)
		}
	}
}
