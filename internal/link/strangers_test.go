package link

import "testing"

func TestStranger(t *testing.T) {
	const code, step = 0x555500001000, 0x555500001234
	arm := func(in ...uint32) (b []byte) {
		for _, w := range in {
			b = le.AppendUint32(b, w)
		}
		return b
	}
	word := func(v uint64) []byte { return le.AppendUint64(nil, v) }
	at := func(name string, addr uint64, b []byte) Stretch { return Stretch{name, addr, b} }
	stub := append(make([]byte, 8), 0xff, 0x25, 0xda, 0x1f, 0, 0, 0x66, 0x90) // at 0x555500001020: jmp [0x555500003000]
	for _, c := range []struct {
		what       string
		jump       uint64
		code, data []Stretch
		to, want   uint64
	}{
		{"a call", 5, []Stretch{at(".text", code, []byte{0x55, 0xe8, 0x2e, 0x02, 0, 0, 0xc3})}, nil, step, code + 5},
		{"a call by a function with a source", 5, []Stretch{at(".text", code+0x100, []byte{0x55, 0xe8, 0x2e, 0x01, 0, 0, 0xc3})}, nil, step, 0},
		{"a call after such a function", 5, []Stretch{at(".text", code+0x10f, []byte{0xc3, 0xe8, 0x1f, 0x01, 0, 0})}, nil, step, code + 0x114},
		{"of another function", 5, []Stretch{at(".text", code, []byte{0xe8, 0x30, 0x02, 0, 0})}, nil, step, 0},
		{"its address", 5, []Stretch{at(".text", code+0x1000, []byte{0x48, 0x8d, 0x05, 0x2d, 0xf2, 0xff, 0xff})}, nil, step, code + 0x1006},
		{"its whole address", 5, []Stretch{at(".text", 0x401000, []byte{0xbf, 0x36, 0x11, 0x40, 0})}, nil, 0x401136, 0x401004},
		{"a small number", 5, []Stretch{at(".text", code, []byte{0xbf, 0x34, 0x12, 0, 0})}, nil, step, 0},
		{"a variable", 5, nil, []Stretch{at(".data", code+0x2004, append(make([]byte, 12), word(step)...))}, step, code + 0x2010},
		{"a variable with a source", 5, nil, []Stretch{at(".data", code+0x100, word(step))}, step, 0},
		{"a slot that nothing uses", 5, nil, []Stretch{at(".got.plt", code+0x2000, word(step))}, step, 0},
		{"a call through a slot and a stub", 5, []Stretch{at(".plt", code+0x18, stub), at(".text", code+0x200, []byte{0xe8, 0x1b, 0xfe, 0xff, 0xff})}, []Stretch{at(".got.plt", code+0x2000, word(step))}, step, code + 0x204},
		{"the same by a function with a source", 5, []Stretch{at(".plt", code+0x18, stub), at(".text", code+0x100, []byte{0xe8, 0x1b, 0xff, 0xff, 0xff})}, []Stretch{at(".got.plt", code+0x2000, word(step))}, step, 0},
		{"arm64: bl", 4, []Stretch{at("__text", code, arm(0xd503201f, 0x9400008c))}, nil, step, code + 7},
		{"arm64: bl elsewhere", 4, []Stretch{at("__text", code, arm(0x9400008e))}, nil, step, 0},
		{"arm64: adrp, add", 4, []Stretch{at("__text", code-0x1000, arm(0xb0000000, 0xd503201f, 0x9108d000))}, nil, step, code - 0x1000 + 11},
		{"arm64: a call through a slot and a stub", 4, []Stretch{at("__stubs", code, arm(0xd0000010, 0xf9400210, 0xd61f0200)), at("__text", code+0x200, arm(0x97ffff80))}, []Stretch{at("__got", code+0x2000, word(step))}, step, code + 0x203},
	} {
		p := &Program{JumpSize: c.jump, ours: ranges{{from: 0x1100, to: 0x1110, name: "known"}}}
		if got := p.Stranger(c.code, c.data, code-0x1000, 1, c.to); got != c.want {
			t.Errorf("%s: %x, want %x", c.what, got, c.want)
		}
	}
}

func TestStrangerInside(t *testing.T) {
	const v, other = 0x555500001200, 0x555500009000
	word := func(v uint64) []byte { return le.AppendUint64(nil, v) }
	for _, c := range []struct {
		to   uint64
		code bool
		want bool
	}{{v, false, true}, {v + 15, false, true}, {v + 16, false, false}, {v - 1, false, false}, {v, true, true}, {v + 8, true, true}, {v + 16, true, false}} {
		var code, data []Stretch
		if c.code {
			code = []Stretch{{".text", other, append([]byte{0x48, 0x8d, 0x05}, le.AppendUint32(nil, uint32(c.to-other-7))...)}}
		} else {
			data = []Stretch{{".data", other, word(c.to)}}
		}
		p := &Program{JumpSize: 5}
		if got := p.Stranger(code, data, 0, 16, v); (got != 0) != c.want {
			t.Errorf("%x, in code %v: %x", c.to, c.code, got)
		}
	}
}
