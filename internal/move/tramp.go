package move

import (
	"errors"
	"slices"
)

// TrampolineSize is more than a trampoline ever takes.
const TrampolineSize = 128

// Trampoline returns the code that a jump leads to: at is where it goes, to
// is where the new code goes on, and flag gets a 1.
func (p *Plan) Trampoline(j Jump, run *Func, at, to, flag uint64) ([]byte, error) {
	if p.Target.arm {
		return p.arm64(j, at, to, flag)
	}
	far := errors.New("the new code is out of reach")
	var b []byte
	rel := func(to uint64, more int) bool {
		v := int64(to) - int64(at) - int64(len(b)+4+more)
		b = le.AppendUint32(b, uint32(v))
		return v == int64(int32(v))
	}
	b = append(b, 0xc7, 0x05) // mov dword [flag], 1
	if !rel(flag, 4) {
		return nil, far
	}
	b = append(b, 1, 0, 0, 0)
	for _, r := range p.Back { // mov reg, [rbp+off]
		b = append(b, 0x48|byte(r.Reg>>3<<2), 0x8b, 0x85|byte(r.Reg&7<<3))
		b = le.AppendUint32(b, uint32(int32(r.Off-run.fp)))
	}
	b = append(b, 0x48, 0x8d, 0xa5) // lea rsp, [rbp+off]
	b = le.AppendUint32(b, uint32(int32(j.SP-run.fp)))
	b = append(b, 0xe9) // jmp
	if !rel(to, 0) {
		return nil, far
	}
	return b, nil
}

// arm64 uses x16 and x17, which any call may change.
func (p *Plan) arm64(j Jump, at, to, flag uint64) ([]byte, error) {
	fp := p.Target.fp - j.SP // always positive
	var ws []uint32
	ws = append(ws,
		0x52800031, // mov w17, #1
		0,          // ldr x16, flag
		0xb9000211, // str w17, [x16]
	)
	if fp>>24 != 0 {
		return nil, errFrame
	}
	for _, r := range p.Back { // ldr reg, [x29, #off]
		off, op := r.Off-p.Target.fp, uint32(0xf9400000)
		if r.Reg >= 64 {
			op = 0xfd400000
		}
		if off < 0 || off > 4095*8 || off%8 != 0 {
			return nil, errFrame
		}
		ws = append(ws, op|uint32(off/8)<<10|29<<5|uint32(r.Reg&31))
	}
	ws = append(ws, 0xd1400000|uint32(fp>>12)<<10|29<<5|16)   // sub x16, x29, #high, lsl #12
	ws = append(ws, 0xd1000000|uint32(fp&0xfff)<<10|16<<5|31) // sub sp, x16, #low
	ws = append(ws, 0, 0xd61f0200)                            // ldr x16, to; br x16
	lit := (len(ws) + 1) &^ 1
	ldr := func(n, word int) { ws[n] = 0x58000000 | uint32(word-n)<<5 | 16 }
	ldr(1, lit)
	ldr(len(ws)-2, lit+2)
	var b []byte
	for _, w := range ws {
		b = le.AppendUint32(b, w)
	}
	b = append(b, slices.Repeat([]byte{0}, lit*4-len(b))...)
	return le.AppendUint64(le.AppendUint64(b, flag), to), nil
}
