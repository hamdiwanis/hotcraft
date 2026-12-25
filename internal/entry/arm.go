package entry

import (
	"errors"
	"fmt"
)

// countARM uses x16 and x17, which a function may not expect anything in. It
// can miss a call if another thread makes one at the same moment.
func countARM(stub, counter uint64) ([]byte, error) {
	page := int64(counter&^0xfff-stub&^0xfff) >> 12
	if page < -(1<<20) || page >= 1<<20 || counter&7 != 0 {
		return nil, errors.New("out of reach")
	}
	slot := uint32(counter&0xfff) >> 3 << 10
	b := le.AppendUint32(nil, 0x90000010|uint32(page&3)<<29|uint32(page>>2&0x7ffff)<<5) // adrp x16, counter
	b = le.AppendUint32(b, 0xf9400211|slot)                                             // ldr x17, [x16, counter]
	b = le.AppendUint32(b, 0x91000631)                                                  // add x17, x17, #1
	return le.AppendUint32(b, 0xf9000211|slot), nil                                     // str x17, [x16, counter]
}

func branchARM(b []byte, base, to uint64) ([]byte, error) {
	d := int64(to - (base + uint64(len(b))))
	if d < -(1<<27) || d >= 1<<27 {
		return nil, errors.New("out of reach")
	}
	return le.AppendUint32(b, 0x14000000|uint32(d>>2)&0x03ffffff), nil
}

// moveARM appends the first instruction of code, which is at address at, and
// a branch to the next. b will be at address base.
func moveARM(b, code []byte, at, base uint64) ([]byte, error) {
	if len(code) < 4 {
		return nil, errors.New("it is too small")
	}
	in := le.Uint32(code)
	switch {
	case in&0x1f000000 == 0x10000000: // adr, adrp: load the address instead
		d := int64(int32(in<<8)>>13)<<2 | int64(in>>29&3)
		to := at + uint64(d)
		if in>>31 == 1 {
			to = at&^0xfff + uint64(d<<12)
		}
		b = le.AppendUint32(b, 0x58000000|2<<5|in&31) // ldr xd, [pc, #8]
		b, err := branchARM(b, base, at+4)
		return le.AppendUint64(b, to), err
	case in>>26 == 0x05: // b
		return branchARM(b, base, at+uint64(int64(int32(in<<6)>>4)))
	case in>>26 == 0x25, in>>24 == 0x54, in&0x7c000000 == 0x34000000:
		return nil, errors.New("it starts with a branch")
	case in&0x3b000000 == 0x18000000, in&0xffe0001f == 0xd4200000: // ldr from a place near it, brk
		return nil, fmt.Errorf("unknown instruction %08x", in)
	}
	return branchARM(le.AppendUint32(b, in), base, at+4)
}
