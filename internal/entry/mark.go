package entry

import "errors"

// Marked returns code for the address stub that sets the byte at mark to 1 and
// jumps to an address. Once it is set, it is only read, because threads that
// write the same memory slow each other down.
func Marked(arch string, to, stub, mark uint64) ([]byte, error) {
	if arch == "arm64" {
		return markARM(to, stub, mark)
	}
	b, err := near([]byte{0x80, 0x3d}, stub, mark-1) // cmp byte ptr [rip + distance], 0
	if err != nil {
		return nil, err
	}
	if b, err = near(append(b, 0, 0x0f, 0x85), stub, to); err != nil { // jne to
		return nil, err
	}
	if b, err = near(append(b, 0xc6, 0x05), stub, mark-1); err != nil { // mov byte ptr [rip + distance], 1
		return nil, err
	}
	return near(append(b, 1, 0xe9), stub, to)
}

func markARM(to, stub, mark uint64) ([]byte, error) {
	page := int64(mark&^0xfff-stub&^0xfff) >> 12
	if page < -(1<<20) || page >= 1<<20 {
		return nil, errors.New("out of reach")
	}
	off := uint32(mark&0xfff) << 10
	b := le.AppendUint32(nil, 0x90000010|uint32(page&3)<<29|uint32(page>>2&0x7ffff)<<5) // adrp x16, mark
	b = le.AppendUint32(b, 0x39400211|off)                                              // ldrb w17, [x16, mark]
	b = le.AppendUint32(b, 0x35000071)                                                  // cbnz w17, to the branch
	b = le.AppendUint32(b, 0x52800031)                                                  // mov w17, #1
	b = le.AppendUint32(b, 0x39000211|off)                                              // strb w17, [x16, mark]
	return branchARM(b, stub, to)
}
