package obj

import "testing"

func TestWritten(t *testing.T) {
	const flags = true
	for _, c := range []struct {
		code    string
		w       uint32
		general uint32
		vector  uint32
		flags   bool
	}{
		{"add w0, w1, #2", 0x11000820, 1 << 0, 0, false},
		{"add sp, sp, #16", 0x910043ff, 0, 0, false},
		{"cmp w0, #118", 0x7101d81f, 0, 0, flags},
		{"tst x3, x0", 0xea00007f, 0, 0, flags},
		{"ccmp w1, #0, #4, ne", 0x7a401824, 0, 0, flags},
		{"csel w3, w4, w5, eq", 0x1a850083, 1 << 3, 0, false},
		{"mov x19, x0", 0xaa0003f3, 0, 0, false},
		{"b.ne", 0x54000041, 0, 0, false},
		{"cbz w0", 0x34000040, 0, 0, false},
		{"nop", 0xd503201f, 0, 0, false},
		{"paciasp", 0xd503233f, 0, 0, false},
		{"pacia1716", 0xd503211f, 1 << 17, 0, false},
		{"mrs x2, tpidr_el0", 0xd53bd042, 1 << 2, 0, false},
		{"mrs x2, rndr", 0xd53b2402, 1 << 2, 0, flags},
		{"msr nzcv, x2", 0xd51b4202, 0, 0, flags},
		{"msr fpcr, x2", 0xd51b4402, 0, 0, false},
		{"ldr w1, [x2, #4]", 0xb9400441, 1 << 1, 0, false},
		{"str w1, [x2, #4]", 0xb9000441, 0, 0, false},
		{"ldrsw x1, [x2, x3]", 0xb8a36841, 1 << 1, 0, false},
		{"prfm pldl1keep, [x0]", 0xf9800000, 0, 0, false},
		{"ldr x1, [x2], #8", 0xf8408441, 1<<1 | 1<<2, 0, false},
		{"str x1, [x2, #8]!", 0xf8008c41, 1 << 2, 0, false},
		{"stp x0, x1, [sp, #-16]!", 0xa9bf07e0, 0, 0, false},
		{"ldp x2, x3, [x4], #16", 0xa8c10c82, 1<<2 | 1<<3 | 1<<4, 0, false},
		{"ldp q0, q1, [x1]", 0xad400420, 0, 1<<0 | 1<<1, false},
		{"str q2, [x1]", 0x3d800022, 0, 0, false},
		{"ldr q2, [x1]", 0x3dc00022, 0, 1 << 2, false},
		{"stlr w1, [x2]", 0x889ffc41, 0, 0, false},
		{"ldar w1, [x2]", 0x88dffc41, 1 << 1, 0, false},
		{"stxr w3, w1, [x2]", 0x88037c41, 1 << 3, 0, false},
		{"cas w3, w1, [x2]", 0x88a37c41, 1 << 3, 0, false},
		{"caspal x8, x9, x2, x3, [x0]", 0x4868fc02, 1<<8 | 1<<9, 0, false},
		{"ldadd w1, w2, [x0]", 0xb8210002, 1 << 2, 0, false},
		{"ld2 {v3.16b, v4.16b}, [x1], #32", 0x4cdf8023, 1 << 1, 1<<3 | 1<<4, false},
		{"fmov x1, d2", 0x9e660041, 1 << 1, 0, false},
		{"fmov d2, x1", 0x9e670022, 0, 1 << 2, false},
		{"fcvtzs w1, d2", 0x1e780041, 1 << 1, 0, false},
		{"scvtf d2, w1", 0x1e620022, 0, 1 << 2, false},
		{"fjcvtzs w1, d2", 0x1e7e0041, 1 << 1, 0, flags},
		{"fcmp d1, d2", 0x1e622020, 0, 0, flags},
		{"umov w1, v2.s[1]", 0x0e0c3c41, 1 << 1, 0, false},
		{"add v1.4s, v2.4s, v3.4s", 0x4ea38441, 0, 1 << 1, false},
	} {
		if r, known := written(c.w); !known || r != (Registers{c.general, c.vector, c.flags}) {
			t.Errorf("%s: %+v, %v", c.code, r, known)
		}
	}
	for code, w := range map[string]uint32{"svc #0": 0xd4000001, "ptrue p0.b": 0x2518e3e0} {
		if _, known := written(w); known {
			t.Errorf("%s: nobody knows", code)
		}
	}
}

// TestWrittenConstants is about code with numbers in it, which may look like instructions.
func TestWrittenConstants(t *testing.T) {
	code := func(words ...uint32) *Atom {
		a := &Atom{Kind: Text}
		for _, w := range words {
			a.Data = le.AppendUint32(a.Data, w)
		}
		a.Size = uint64(len(a.Data))
		return a
	}
	const add, ret, literal, looksLikeMov = 0x11000820, 0xd65f03c0, 0x18000041, 0xaa0003e5 // literal: ldr w1, 8 bytes on
	f := &File{arm64: true}
	if surely, may, _ := f.Written(code(add, ret)); surely != (Registers{general: 1}) || may != surely {
		t.Errorf("without: surely %+v, maybe %+v", surely, may)
	}
	if surely, may, _ := f.Written(code(literal, ret, looksLikeMov)); surely != (Registers{}) || may.general&(1<<1) == 0 {
		t.Errorf("with a constant: surely %+v, maybe %+v", surely, may)
	}
}
