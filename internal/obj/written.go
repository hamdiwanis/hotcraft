package obj

import (
	"encoding/binary"

	"github.com/hamdiwanis/hotcraft/internal/x86"
)

// Registers is a set of those of arm64 that a function may overwrite: x0 to x18, the
// vector registers, and the flags.
type Registers struct {
	general, vector uint32
	flags           bool
}

// scratch leaves out what every function has to restore, and the number that stands for
// none or for the stack pointer.
const scratch = 1<<19 - 1

// AllRegisters is what an unknown function may overwrite.
var AllRegisters = Registers{scratch, 1<<32 - 1, true}

func (r *Registers) Add(o Registers) {
	r.general |= o.general
	r.vector |= o.vector
	r.flags = r.flags || o.flags
}

// Within reports whether another set has all of these.
func (r Registers) Within(o Registers) bool {
	return r.general&^o.general == 0 && r.vector&^o.vector == 0 && (o.flags || !r.flags)
}

// Written returns what the instructions of an arm64 function surely overwrite, and what
// they may. calls lists the others that it calls: nil if only the running program knows which.
func (f *File) Written(a *Atom) (surely, may Registers, calls []*Sym) {
	steps, ok := f.steps(a)
	if !f.arm64 || !ok {
		return surely, AllRegisters, nil
	}
	tables, constants := len(f.Cases(a)) > 0, false
	for _, s := range steps {
		if s.call != nil || s.kind == x86.CallAny || s.kind == x86.JumpAny && !tables {
			calls = append(calls, s.call)
			continue
		}
		code := binary.LittleEndian.Uint32(s.atom.Data[s.at:])
		constants = constants || code&0x3b000000 == 0x18000000 // a load from the code itself: what looks like an instruction may be a number
		w, known := written(code)
		if !known {
			may = AllRegisters
			continue
		}
		surely.Add(w)
		may.Add(w)
	}
	if constants {
		surely = Registers{}
	}
	return surely, may, calls
}

// written returns the registers that an arm64 instruction overwrites. known is false if
// that isn't clear.
func written(w uint32) (r Registers, known bool) {
	is := func(mask, bits uint32) bool { return w&mask == bits }
	general := func(at int) { r.general |= 1 << (w >> at & 31) & scratch }
	vectors := func(n uint32) {
		for i := range n {
			r.vector |= 1 << ((w + i) & 31)
		}
	}
	const first = 0 // where an instruction names one
	switch {
	case is(0x1c000000, 0x10000000): // with a constant
		general(first)
		r.flags = is(0x3f800000, 0x31000000) || is(0x7f800000, 0x72000000)
	case is(0x1c000000, 0x14000000): // jumps, and the system
		switch {
		case is(0xfe000000, 0x54000000), is(0x7c000000, 0x34000000), is(0x7c000000, 0x14000000), is(0xfffff01f, 0xd503301f),
			is(0xfffffc1f, 0xd65f0000), is(0xfffffbff, 0xd65f0bff), is(0xffe00000, 0xd4200000):
		case is(0xffffff3f, 0xd503211f):
			r.general = 1 << 17 // signs what it has
		case is(0xfffff01f, 0xd503201f):
		case is(0xfff00000, 0xd5300000):
			general(first)
			r.flags = is(0xffffffc0, 0xd53b2400) // random numbers
		case is(0xfff00000, 0xd5100000):
			r.flags = is(0xffffffe0, 0xd51b4200)
		default:
			return r, false
		}
	case is(0x0e000000, 0x0a000000): // with registers
		switch {
		case is(0x3fe00000, 0x3a400000):
			r.flags = true
		case is(0x1fe00000, 0x1a000000) && w&0xfc00 != 0:
			return r, false
		default:
			general(first)
			r.flags = is(0x3f000000, 0x2b000000) || is(0x3f200000, 0x2b200000) || is(0x7f000000, 0x6a000000) || is(0x3fe00000, 0x3a000000) || is(0xffe0fc00, 0xbac00000)
		}
	case is(0x0e000000, 0x0e000000): // with vectors
		switch {
		case is(0x5f203c00, 0x1e202000), is(0x5f200c00, 0x1e200400):
			r.flags = true
		case is(0x5f20fc00, 0x1e200000):
			if op := w >> 16 & 7; op == 2 || op == 3 || op == 7 {
				vectors(1)
			} else {
				general(first)
				r.flags = is(0xfffffc00, 0x1e7e0000)
			}
		case is(0x5f200000, 0x1e000000) && w>>16&7 < 2, is(0xbfe0fc00, 0x0e003c00), is(0xbfe0fc00, 0x0e002c00):
			general(first)
		default:
			vectors(1)
		}
	case is(0x0a000000, 0x08000000): // loads and stores
		return transfer(w)
	default:
		return r, false
	}
	return r, true
}

func transfer(w uint32) (r Registers, known bool) {
	is := func(mask, bits uint32) bool { return w&mask == bits }
	general := func(at int) { r.general |= 1 << (w >> at & 31) & scratch }
	vector, loads := is(1<<26, 1<<26), is(1<<22, 1<<22)
	into := func(at int) {
		if vector {
			r.vector |= 1 << (w >> at & 31)
		} else {
			general(at)
		}
	}
	const first, base, second, status = 0, 5, 10, 16 // where an instruction names them
	switch {
	case is(0x3b000000, 0x18000000):
		if vector || w>>30 != 3 {
			into(first)
		}
	case is(0x3a000000, 0x28000000):
		if loads {
			into(first)
			into(second)
		}
		if is(1<<23, 1<<23) {
			general(base)
		}
	case is(0x3f000000, 0x08000000):
		switch swaps := is(1<<21, 1<<21); {
		case swaps && (is(1<<23, 1<<23) || is(1<<31, 0)): // casp takes two in a row
			general(status)
			if is(1<<23, 0) {
				r.general |= 1 << (w>>status&31 + 1) & scratch
			}
		case loads:
			general(first)
			if swaps {
				general(second)
			}
		case is(1<<23, 0):
			general(status)
		}
	case is(0x3f200c00, 0x38200000):
		general(first)
	case is(0x3b200000, 0x38000000), is(0x3b200c00, 0x38200800), is(0x3b000000, 0x39000000):
		op := w >> 22 & 3
		if vector && loads || !vector && op != 0 && !(w>>30 == 3 && op == 2) {
			into(first)
		}
		if is(0x3b200400, 0x38000400) {
			general(base)
		}
	case is(0x3f200c00, 0x19000000):
		if w>>22&3 != 0 && !(w>>30 == 3 && w>>22&3 == 2) {
			general(first)
		}
	case is(0xbe000000, 0x0c000000):
		n := uint32(1)
		if is(1<<24, 0) {
			n = [16]uint32{0: 4, 2: 4, 4: 3, 6: 3, 7: 1, 8: 2, 10: 2}[w>>12&15]
			if n == 0 {
				return r, false
			}
		} else {
			n += w>>13&1<<1 | w>>21&1
		}
		if loads {
			for i := range n {
				r.vector |= 1 << ((w + i) & 31)
			}
		}
		if is(1<<23, 1<<23) {
			general(base)
		}
	default:
		return r, false
	}
	return r, true
}
