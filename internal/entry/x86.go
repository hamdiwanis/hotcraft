package entry

import (
	"errors"
	"fmt"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

const x86Jump = 5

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

// moveX86 appends the instructions of code, which is at address at, that begin
// before end. They do the same in their new place. b will be at address base.
func moveX86(b, code []byte, end int, at, base uint64) ([]byte, error) {
	i := 0
	for i < end {
		in, ok := x86.Decode(code[i:])
		if !ok || code[i] == Breakpoint {
			return nil, fmt.Errorf("unknown instruction % x", code[i:min(len(code), i+8)])
		}
		this := code[i : i+in.Len]
		next := at + uint64(i+in.Len)
		var err error
		switch {
		case in.Kind == x86.JumpIf:
			return nil, errors.New("it starts with a branch")
		case in.Kind == x86.Jump, in.Kind == x86.Call:
			if in.Kind == x86.Call {
				// A real call would leave a return address that no unwind table
				// covers. This one leaves the original's: push it, both halves.
				b = le.AppendUint32(append(b, 0x68), uint32(next))
				b = le.AppendUint32(append(b, 0xc7, 0x44, 0x24, 0x04), uint32(next>>32))
			}
			b, err = near(append(b, 0xe9), base, next+uint64(in.Rel))
		case in.Disp != 0:
			to := next + uint64(int64(int32(le.Uint32(this[in.Disp:]))))
			d := int64(to - (base + uint64(len(b)+in.Len)))
			if d != int64(int32(d)) {
				err = errors.New("out of reach")
			}
			b = append(b, this...)
			le.PutUint32(b[len(b)-in.Len+in.Disp:], uint32(d))
		default:
			b = append(b, this...)
		}
		if err != nil {
			return nil, err
		}
		i += in.Len
	}
	return near(append(b, 0xe9), base, at+uint64(i))
}
