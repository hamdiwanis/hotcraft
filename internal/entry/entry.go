// Package entry works with the first instructions of a function, which a jump
// written over them replaces.
package entry

import "encoding/binary"

var le = binary.LittleEndian

// Counted returns code for the address stub. It adds 1 to the counter, does
// what the first instructions of the function at address at do, and goes on
// behind them. code is the function's, and a jump takes its bytes up to end.
func Counted(arch string, code []byte, end int, at, stub, counter uint64) ([]byte, error) {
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
	return moveX86(b, code, end, at, stub)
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
