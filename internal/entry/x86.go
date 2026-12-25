package entry

import (
	"errors"
	"fmt"
	"slices"
)

// inst is an x86-64 instruction, as far as moving it needs to know it.
type inst struct {
	n     int  // its length
	op    byte // without prefixes
	long  bool // op follows a 0f, or a prefix that stands for one
	modrm int  // where the ModRM byte is, or 0
	rel   int  // how many bytes at its end are the distance of a branch
}

// decode reads the instruction at the start of b. It fails if it doesn't know
// it.
func decode(b []byte) (in inst, ok bool) {
	size := len(b)
	b = append(slices.Clone(b[:min(len(b), 16)]), make([]byte, 16)...)
	i, short, narrow, wide := 0, false, false, false
	for ; i < 15; i++ {
		switch b[i] {
		case 0x66:
			short = true
			continue
		case 0x67:
			narrow = true
			continue
		case 0xf0, 0xf2, 0xf3, 0x2e, 0x36, 0x3e, 0x26, 0x64, 0x65:
			continue
		}
		break
	}
	if i > 14 {
		return in, false
	}
	table := 0
	switch {
	case b[i] == 0xc5:
		table, i = 1, i+2
	case b[i] == 0xc4:
		table, i = int(b[i+1]&31), i+3
	case b[i] == 0x62:
		table, i = int(b[i+1]&7), i+4
	default:
		if b[i]&0xf0 == 0x40 {
			wide = b[i]&8 != 0
			i++
		}
		if b[i] == 0x0f {
			table, i = 1, i+1
			switch b[i] {
			case 0x38:
				table, i = 2, i+1
			case 0x3a:
				table, i = 3, i+1
			}
		}
	}
	in.op, in.long = b[i], table != 0
	i++
	full := 4
	if short && !wide {
		full = 2
	}
	modrm, value := false, 0
	switch op := in.op; table {
	case 0:
		switch {
		case op < 0x40 && op&7 < 4, op == 0x63, op >= 0x84 && op <= 0x8f, op >= 0xd0 && op <= 0xd3, op >= 0xd8 && op <= 0xdf, op >= 0xfe:
			modrm = true
		case op < 0x40 && op&7 == 4, op == 0x6a, op == 0xa8, op >= 0xb0 && op <= 0xb7, op == 0xcd, op >= 0xe4 && op <= 0xe7:
			value = 1
		case op < 0x40 && op&7 == 5, op == 0x68, op == 0xa9:
			value = full
		case op == 0x6b, op == 0x80, op == 0x83, op == 0xc0, op == 0xc1, op == 0xc6:
			modrm, value = true, 1
		case op == 0x69, op == 0x81, op == 0xc7:
			modrm, value = true, full
		case op >= 0x70 && op <= 0x7f, op >= 0xe0 && op <= 0xe3, op == 0xeb:
			in.rel = 1
		case op == 0xe8, op == 0xe9:
			in.rel = 4
		case op >= 0xa0 && op <= 0xa3:
			value = 8
			if narrow {
				value = 4
			}
		case op >= 0xb8 && op <= 0xbf:
			if value = full; wide {
				value = 8
			}
		case op == 0xc2, op == 0xca:
			value = 2
		case op == 0xc8:
			value = 3
		case op == 0xf6, op == 0xf7:
			modrm = true
			if b[i]&0x30 == 0 {
				if value = 1; op == 0xf7 {
					value = full
				}
			}
		case op >= 0x50 && op <= 0x5f, op >= 0x6c && op <= 0x6f, op >= 0x90 && op <= 0x9f && op != 0x9a, op >= 0xa4 && op <= 0xaf,
			op == 0xc3, op == 0xc9, op == 0xcb, op == 0xcc, op == 0xcf, op == 0xd7, op >= 0xec && op <= 0xf5, op >= 0xf8 && op <= 0xfd:
		default:
			return in, false
		}
	case 1:
		switch {
		case op >= 0x80 && op <= 0x8f:
			in.rel = 4
		case op == 0x04, op == 0x0a, op == 0x0c, op >= 0x24 && op <= 0x27, op == 0x36, op >= 0x39 && op <= 0x3f, op == 0xa6, op == 0xa7:
			return in, false
		case op >= 0x05 && op <= 0x0b, op == 0x0e, op >= 0x30 && op <= 0x37, op == 0x77, op >= 0xa0 && op <= 0xa2, op >= 0xa8 && op <= 0xaa, op >= 0xc8 && op <= 0xcf:
		case op == 0x0f, op >= 0x70 && op <= 0x73, op == 0xa4, op == 0xac, op == 0xba, op == 0xc2, op >= 0xc4 && op <= 0xc6:
			modrm, value = true, 1
		default:
			modrm = true
		}
	case 2, 5, 6:
		modrm = true
	case 3:
		modrm, value = true, 1
	default:
		return in, false
	}
	if modrm {
		in.modrm = i
		m := b[i]
		i++
		mod, base := m>>6, m&7
		if mod != 3 && base == 4 {
			base = b[i] & 7
			i++
		}
		switch {
		case mod == 1:
			i++
		case mod == 2, mod == 0 && base == 5:
			i += 4
		}
	}
	in.n = i + value + in.rel
	return in, in.n <= size
}

// target is where a branch at address at leads to.
func (in inst) target(b []byte, at uint64) uint64 {
	end := at + uint64(in.n)
	if in.rel == 1 {
		return end + uint64(int64(int8(b[in.n-1])))
	}
	return end + uint64(int64(int32(le.Uint32(b[in.n-4:]))))
}

const x86Jump = 5

// loopsX86 reports whether a function has a branch back into its first bytes,
// other than to the very first.
func loopsX86(code []byte) bool {
	for i := 0; i < len(code); {
		in, ok := decode(code[i:])
		if !ok {
			i++ // the next instructions come into step again
			continue
		}
		if in.rel != 0 {
			if t := in.target(code[i:], uint64(i)); t > 0 && t < x86Jump {
				return true
			}
		}
		i += in.n
	}
	return false
}

func countX86(stub, counter uint64) ([]byte, error) {
	b := []byte{0xf0, 0x48, 0xff, 0x05} // lock inc qword ptr [rip + distance]
	return near(b, stub, counter)
}

// near appends the distance from the end of an instruction to an address.
func near(b []byte, base, to uint64) ([]byte, error) {
	d := int64(to - (base + uint64(len(b)) + 4))
	if d != int64(int32(d)) {
		return nil, errors.New("out of reach")
	}
	return le.AppendUint32(b, uint32(d)), nil
}

// moveX86 appends the instructions at the start of code, which is at address
// at, that a jump written there overwrites. They do the same in their new
// place. b will be at address base.
func moveX86(b, code []byte, at, base uint64) ([]byte, error) {
	i := 0
	for i < x86Jump {
		in, ok := decode(code[i:])
		if !ok || !in.long && in.op == 0xcc {
			return nil, fmt.Errorf("unknown instruction % x", code[i:min(len(code), i+8)])
		}
		this := code[i : i+in.n]
		var err error
		switch {
		case in.rel != 0 && (in.long || in.op != 0xe8 && in.op != 0xe9 && in.op != 0xeb):
			return nil, errors.New("it starts with a branch")
		case in.rel != 0:
			if in.op == 0xe8 {
				// A real call would leave a return address that no unwind table
				// covers. This one leaves the original's: push it, both halves.
				back := at + uint64(i+in.n)
				b = le.AppendUint32(append(b, 0x68), uint32(back))
				b = le.AppendUint32(append(b, 0xc7, 0x44, 0x24, 0x04), uint32(back>>32))
			}
			b, err = near(append(b, 0xe9), base, in.target(this, at+uint64(i)))
		case in.modrm != 0 && this[in.modrm]&0xc7 == 5:
			to := at + uint64(i+in.n) + uint64(int64(int32(le.Uint32(this[in.modrm+1:]))))
			d := int64(to - (base + uint64(len(b)+in.n)))
			if d != int64(int32(d)) {
				err = errors.New("out of reach")
			}
			b = append(b, this...)
			le.PutUint32(b[len(b)-in.n+in.modrm+1:], uint32(d))
		default:
			b = append(b, this...)
		}
		if err != nil {
			return nil, err
		}
		i += in.n
	}
	return near(append(b, 0xe9), base, at+uint64(i))
}
