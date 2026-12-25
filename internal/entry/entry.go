// Package entry works with the first instructions of a function, which a jump
// written over them replaces.
package entry

import "encoding/binary"

var le = binary.LittleEndian

// Loops reports whether a function has a branch back into the bytes that a
// jump at its start takes. A call that is still running would go on in the
// middle of the jump.
func Loops(arch string, code []byte) bool {
	return arch == "amd64" && loopsX86(code)
}

// Counted returns code for the address stub. It adds 1 to the counter, does
// what the first instructions of the function at address at do, and goes on
// behind them. code is the function's.
func Counted(arch string, code []byte, at, stub, counter uint64) ([]byte, error) {
	if arch == "arm64" {
		b, err := countARM(stub, counter)
		if err != nil {
			return nil, err
		}
		return moveARM(b, code, at, stub)
	}
	b, err := countX86(stub, counter)
	if err != nil {
		return nil, err
	}
	return moveX86(b, code, at, stub)
}

// CountedJump returns code for the address stub that adds 1 to the counter and
// jumps to an address.
func CountedJump(arch string, to, stub, counter uint64) ([]byte, error) {
	if arch == "arm64" {
		b, err := countARM(stub, counter)
		if err != nil {
			return nil, err
		}
		return branchARM(b, stub, to)
	}
	b, err := countX86(stub, counter)
	if err != nil {
		return nil, err
	}
	return near(append(b, 0xe9), stub, to)
}
