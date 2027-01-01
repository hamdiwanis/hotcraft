package obj

import "github.com/hamdiwanis/hotcraft/internal/x86"

// Uses reports whether the file's code may read a variable, and write it. If
// an instruction isn't a plain load or store, or something takes the address,
// it may do both.
func (f *File) Uses(v *Atom) (read, written bool) {
	for _, a := range f.Atoms {
		starts := map[uint64]uint64{} // of the instruction with a relocation
		for _, r := range a.Relocs {
			if r.Sym.Atom != v {
				continue
			}
			if a.Kind == Text && r.Kind == Page21 {
				continue // another relocation has the rest of the address
			}
			if a.Kind == Text && r.Kind == PageOff12 {
				w := le.Uint32(a.Data[r.Off:])
				load, store := access64(w)
				if w&0x7f800000 == 0x11000000 { // add
					load, store = a.through(r.Off)
				}
				read, written = read || load, written || store
				continue
			}
			if a.Kind != Text || r.Kind != PCRel32 {
				return true, true
			}
			if len(starts) == 0 {
				starts = a.instructions()
			}
			from, ok := starts[r.Off]
			if !ok {
				return true, true
			}
			load, store := access(a.Data[from:r.Off])
			read, written = read || load, written || store
		}
	}
	return read, written
}

// instructions returns, for each place with a relocation, where the
// instruction around it starts.
func (a *Atom) instructions() map[uint64]uint64 {
	out := map[uint64]uint64{}
	rs := a.Relocs
	for at := 0; at < len(a.Data); {
		in, ok := x86.Decode(a.Data[at:])
		if !ok {
			break
		}
		for len(rs) > 0 && rs[0].Off < uint64(at+in.Len) {
			if rs[0].Off >= uint64(at) {
				out[rs[0].Off] = uint64(at)
			}
			rs = rs[1:]
		}
		at += in.Len
	}
	return out
}

// access64 looks at an arm64 instruction.
func access64(w uint32) (load, store bool) {
	if w&0x3b000000 != 0x39000000 {
		return true, true
	}
	opc, vector := w>>22&3, w>>26&1 == 1
	store = opc == 0 || vector && opc == 2
	return !store, store
}

// access looks at an x86-64 instruction up to the address of its operand in
// memory.
func access(b []byte) (load, store bool) {
	prefix := byte(0)
	for len(b) > 0 {
		if p := b[0]; p == 0x66 || p == 0xf2 || p == 0xf3 {
			prefix = p
		} else if p&0xf0 != 0x40 {
			break
		}
		b = b[1:]
	}
	vex := false
	if len(b) == 4 && b[0] == 0xc5 || len(b) == 5 && b[0] == 0xc4 && b[1]&0x1f == 1 {
		n := len(b)
		vex, prefix = true, [4]byte{0, 0x66, 0xf3, 0xf2}[b[n-3]&3]
		b = []byte{0x0f, b[n-2], b[n-1]}
	}
	is := func(op byte, list ...byte) bool {
		for _, o := range list {
			if o == op {
				return true
			}
		}
		return false
	}
	switch {
	case len(b) == 2 && b[1]&0xc7 == 0x05:
		op, more := b[0], b[1]>>3&7
		switch {
		case op < 0x40 && op&7 <= 3 && (op&7 >= 2 || op >= 0x38), is(op, 0x63, 0x69, 0x6b, 0x84, 0x85, 0x8a, 0x8b):
			return true, false
		case op >= 0x80 && op <= 0x83 && more == 7, op&0xfe == 0xf6 && more != 2 && more != 3, op == 0xff && is(more, 2, 4, 6):
			return true, false
		case is(op, 0x88, 0x89, 0xc6, 0xc7):
			return false, true
		case is(op, 0xd9, 0xdd) && more == 0, op == 0xdb && more == 5:
			return true, false
		case is(op, 0xd9, 0xdd) && is(more, 2, 3), op == 0xdb && more == 7:
			return false, true
		}
	case len(b) == 3 && b[0] == 0x0f && b[2]&0xc7 == 0x05:
		op := b[1]
		switch {
		case vex && op >= 0x90 && op <= 0x9f: // mask registers
		case is(op, 0x10, 0x28, 0x2a, 0x2c, 0x2d, 0x2e, 0x2f, 0x6e, 0x6f, 0xaf, 0xb6, 0xb7, 0xbe, 0xbf), op >= 0x40 && op <= 0x5f, op == 0x7e && prefix == 0xf3:
			return true, false
		case is(op, 0x11, 0x29, 0xd6), op == 0x7f, op == 0x7e && prefix != 0xf3, op >= 0x90 && op <= 0x9f:
			return false, true
		}
	case len(b) == 5 && b[0] == 0xc4 && b[1]&0x1f == 2 && b[4]&0xc7 == 0x05:
		if op := b[3]; op >= 0x96 && op <= 0xbf || is(op, 0x18, 0x19, 0x1a, 0xf2, 0xf3, 0xf5, 0xf7) { // a*b+c, broadcasts, bits
			return true, false
		}
	}
	return true, true
}
