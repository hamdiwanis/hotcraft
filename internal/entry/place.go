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

// Begins reports whether an instruction of an x86-64 function begins at an
// offset, or can't be read there. One begins at from.
func Begins(code []byte, from, off int) bool {
	for from < off {
		in, ok := x86.Decode(code[from:])
		if !ok {
			return true
		}
		from += in.Len
	}
	return from == off && off < len(code)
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
