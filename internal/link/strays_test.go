package link

import (
	"slices"
	"testing"
)

func TestTargets(t *testing.T) {
	x86 := []byte{
		0x90,
		0xe8, 0xfb, 0x0f, 0, 0, // call .+0x1000
		0x0f, 0x85, 0xfa, 0x1f, 0, 0, // jne .+0x2000
		0x48, 0x8d, 0x05, 0, 1, 0, 0, // lea 0x100(%rip), %rax
		0x81, 0x3d, 0, 2, 0, 0, 0x78, 0x56, 0x34, 0x12, // cmpl $0x12345678, 0x200(%rip)
		0x80, 0x3d, 0, 3, 0, 0, 1, // cmpb $1, 0x300(%rip)
	}
	var arm []byte
	for _, in := range []uint32{
		0xd503201f, // nop
		0x97ffffff, // bl .-4
		0x14000040, // b .+0x100
		0xf0000000, // adrp x0, 3 pages on
		0x91048c00, // add x0, x0, #0x123
		0xd0ffffe1, // adrp x1, 2 pages back
		0xd503201f, // nop
		0xb9404022, // ldr w2, [x1, #0x40]
		0xf9002422, // str x2, [x1, #0x48]
		0x3dc01420, // ldr q0, [x1, #0x50]
		0x30ffffc3, // adr x3, .-7
		0x58000104, // ldr x4, .+0x20
	} {
		arm = le.AppendUint32(arm, in)
	}
	x86Local := []byte{
		0x64, 0x48, 0x8b, 0x04, 0x25, 0xf8, 0xff, 0xff, 0xff, // mov %fs:-8, %rax
		0x64, 0x89, 0x04, 0x25, 0xf0, 0xff, 0xff, 0xff, // mov %eax, %fs:-16
	}
	var armLocal []byte
	for _, in := range []uint32{
		0xd53bd040, // mrs x0, tpidr_el0
		0x91400000, // add x0, x0, #0, lsl #12
		0x91004000, // add x0, x0, #0x10
		0x91400501, // add x1, x8, #1, lsl #12
		0xb9404022, // ldr w2, [x1, #0x40]
	} {
		armLocal = le.AppendUint32(armLocal, in)
	}
	for _, c := range []struct {
		name string
		f    func([]byte, uint64, func(uint64))
		code []byte
		want []uint64
	}{
		{"x86", targetsX86, x86, []uint64{0x11001, 0x12006, 0x10113, 0x1021d, 0x10324}},
		{"arm64", targetsARM64, arm, []uint64{0x10000, 0x10108, 0x13123, 0xe040, 0xe048, 0xe050, 0x10021, 0x1004c}},
		{"x86 thread-locals", offsetsX86, x86Local, []uint64{^uint64(7), ^uint64(15)}},
		{"arm64 thread-locals", offsetsARM64, armLocal, []uint64{0x10, 0x1040}},
	} {
		var got []uint64
		c.f(c.code, 0x10000, func(a uint64) { got = append(got, a) })
		for _, w := range c.want {
			if !slices.Contains(got, w) {
				t.Errorf("%s: %#x is missing in %#x", c.name, w, got)
			}
		}
	}
}

// Next to a variable that moves there may be one that code uses.
func TestMoreBytes(t *testing.T) {
	const pie = 1 << 32
	one, any := []uint64{1}, []uint64{0, 1, 2, 4}
	for _, c := range []struct {
		name string
		code []byte
		more []uint64
	}{
		{"lea d(%rip), %rdi", []byte{0x90, 0x90, 0x90, 0x48, 0x8d, 0x3d}, []uint64{0}},
		{"cmpb $0, d(%rip)", []byte{0xf3, 0x0f, 0x1e, 0xfa, 0x80, 0x3d}, one},
		{"add $1, d(%rip)", []byte{0x90, 0x90, 0x90, 0x48, 0x83, 0x05}, one},
		{"cmp d(%rip), %eax", []byte{0x90, 0x90, 0x90, 0x90, 0x3b, 0x05}, any},
		{"cmpl $1, d(%rip)", []byte{0x90, 0x90, 0x90, 0x90, 0x81, 0x3d}, any},
		{"lock xadd %eax, d(%rip)", []byte{0x90, 0x90, 0xf0, 0x0f, 0xc1, 0x05}, any},
		{"vpackssdw d(%rip), %xmm0, %xmm0", []byte{0x90, 0x90, 0xc5, 0xf9, 0x6b, 0x05}, any},
		{"vpackssdw d(%rip), %xmm8, %xmm0", []byte{0x90, 0xc4, 0xe1, 0x39, 0x6b, 0x05}, any},
		{"vpackssdw d(%rip), %zmm0, %zmm0", []byte{0x62, 0xf1, 0x7d, 0x48, 0x6b, 0x05}, any},
	} {
		var got []uint64
		end := pie + uint64(len(c.code)) + 4 + 0x100
		targetsX86(append(c.code, 0, 1, 0, 0), pie, func(a uint64) { got = append(got, a-end) })
		if !slices.Equal(got, c.more) {
			t.Errorf("%s: %d after the end, want %d", c.name, got, c.more)
		}
	}
}

func TestRanges(t *testing.T) {
	r := ranges{{from: 0x500, to: 0x501, name: "f"}, {from: 0x100, to: 0x400, name: "outer"}, {from: 0x200, to: 0x210, name: "inner"}}.sorted()
	for at, want := range map[uint64]string{0x0: "", 0x100: "outer", 0x208: "inner", 0x300: "outer", 0x400: "", 0x500: "f", 0x501: ""} {
		got := ""
		if o := r.at(at); o != nil {
			got = o.name
		}
		if got != want {
			t.Errorf("at %#x: %q, want %q", at, got, want)
		}
	}
}
