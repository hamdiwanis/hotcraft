package entry

import "bytes"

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

// Into reports whether an x86-64 function has a branch to the bytes in [from, to).
func Into(code []byte, from, to int) bool {
	for i := 0; i < len(code); {
		in, ok := decode(code[i:])
		if !ok {
			i++
			continue
		}
		if in.rel != 0 {
			if t := int64(in.target(code[i:], uint64(i))); t >= int64(from) && t < int64(to) {
				return true
			}
		}
		i += in.n
	}
	return false
}

// Breakpoint is int3 of x86-64.
const Breakpoint = 0xcc

// Heal takes a debugger's breakpoints out of an x86-64 function. old is the code without addresses.
func Heal(code, old []byte) {
	for i := 0; i < min(len(code), len(old)); {
		if code[i] == Breakpoint {
			code[i] = old[i]
		}
		if in, ok := decode(code[i:]); ok {
			i += in.n
		} else {
			i++
		}
	}
}
