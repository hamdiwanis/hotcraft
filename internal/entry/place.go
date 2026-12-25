package entry

import (
	"bytes"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Push returns where "push rbp; mov rbp, rsp" is at the start of an x86-64 function, or -1.
func Push(code []byte) int {
	at := 0
	if bytes.HasPrefix(code, []byte{0xf3, 0x0f, 0x1e, 0xfa}) { // endbr64
		at = 4
	}
	if len(code) >= at+1+x86Jump && (bytes.HasPrefix(code[at:], []byte{0x55, 0x48, 0x89, 0xe5}) || bytes.HasPrefix(code[at:], []byte{0x55, 0x48, 0x8b, 0xec})) {
		return at
	}
	return -1
}

// Place returns where a jump over the start of an x86-64 function goes: behind
// "push rbp", or at the very start if it begins in another way.
func Place(code []byte) int {
	if at := Push(code); at >= 0 && !Into(code, at+1, at+1+x86Jump) {
		return at + 1
	}
	return 0
}

// Into reports whether an x86-64 function has a branch to the bytes in [from, to).
func Into(code []byte, from, to int) bool {
	for i := 0; i < len(code); {
		in, ok := x86.Decode(code[i:])
		if !ok {
			i++ // the next instructions come into step again
			continue
		}
		i += in.Len
		if in.Kind == x86.Jump || in.Kind == x86.JumpIf || in.Kind == x86.Call {
			if t := i + int(in.Rel); t >= from && t < to {
				return true
			}
		}
	}
	return false
}

// Prefixes returns how many bytes a jump at an offset gets in front, 0 or 1, so
// that no instruction of the x86-64 code begins in its last byte. It returns 0
// if neither will do. Nothing can lead to the byte that 1 adds.
func Prefixes(code []byte, at int) int {
	const last = x86Jump - 1
	i := at
	for i < at+last {
		in, ok := x86.Decode(code[i:])
		if !ok {
			return 0
		}
		i += in.Len
	}
	if in, ok := x86.Decode(code[i:]); ok && i == at+last && in.Len > 1 {
		return 1
	}
	return 0
}

// Breakpoint is int3 of x86-64.
const Breakpoint = 0xcc

// Heal takes a debugger's breakpoints out of an x86-64 function. old is the code without addresses.
func Heal(code, old []byte) {
	for i := 0; i < min(len(code), len(old)); {
		if code[i] == Breakpoint {
			code[i] = old[i]
		}
		if in, ok := x86.Decode(code[i:]); ok {
			i += in.Len
		} else {
			i++
		}
	}
}
