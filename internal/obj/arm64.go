package obj

// through reports whether an arm64 instruction that has just computed a variable's address is
// followed only by plain loads and stores there. It returns true for both if the address may
// go anywhere else.
func (a *Atom) through(at uint64) (read, written bool) {
	reg := le.Uint32(a.Data[at:]) & 31
	seen := map[uint64]bool{}
	for todo := []uint64{at + 4}; len(todo) > 0; {
		i := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[i] {
			continue
		}
		if seen[i] = true; i+4 > uint64(len(a.Data)) {
			return true, true
		}
		w := le.Uint32(a.Data[i:])
		d, n := w&31, w>>5&31
		to := func(shift, bits int) uint64 { return i + uint64(int64(int32(w<<(32-shift-bits)))>>(32-bits)*4) }
		switch {
		case w&0x3b000000 == 0x39000000 && n == reg: // a load or store
			load, store := access64(w)
			if store && d == reg && w>>26&1 == 0 {
				return true, true
			}
			if read, written = read || load, written || store; load && d == reg && w>>26&1 == 0 {
				continue
			}
		case d == reg && n != reg && (w&0x3b000000 == 0x39000000 && w>>22&3 != 0 && w>>26&1 == 0 || w&0x1f000000 == 0x11000000),
			d == reg && (w&0x1f000000 == 0x10000000 || w&0x1f800000 == 0x12800000 && w>>29&3 != 3): // it gets another value
			continue
		case w&0xfc000000 == 0x14000000: // b
			if calls(a, i) {
				return true, true
			}
			todo = append(todo, to(0, 26))
			continue
		case w&0xff000000 == 0x54000000: // b.cond
			todo = append(todo, to(5, 19))
		case w&0x7e000000 == 0x34000000 && d != reg: // cbz
			todo = append(todo, to(5, 19))
		case w&0x7e000000 == 0x36000000 && d != reg: // tbz
			todo = append(todo, to(5, 14))
		case w == 0xd65f03c0 && reg > 0 && reg < 19: // ret
			continue
		case d != reg && (w&0x1f000000 == 0x10000000 || w&0x1f800000 == 0x12800000): // adr, mov of a constant
		case n != reg && (w&0x1c000000 == 0x10000000 && d != reg || w&0x3b000000 == 0x39000000 && (d != reg || w>>26&1 == 1)): // no third register
		case w&0x5f000000 == 0x1e000000 && w&0xfc00 != 0: // only floating-point registers
		case w&0x5f20fc00 == 0x1e200000 && w>>17&3 != 1 && w>>16&7 != 7: // to an integer
			if d == reg {
				continue
			}
		case w&0x1c000000 == 0x14000000, d == reg, n == reg, w>>10&31 == reg, w>>16&31 == reg:
			return true, true
		}
		todo = append(todo, i+4)
	}
	return read, written
}

func calls(a *Atom, at uint64) bool {
	for _, r := range a.Relocs {
		if r.Off == at {
			return true
		}
	}
	return false
}

// casesARM returns the places that the jump tables of an arm64 function lead to. They have
// distances from a place in it, without relocations.
func (a *Atom) casesARM() (out []int64) {
	word := func(i int) uint32 { return le.Uint32(a.Data[i:]) }
	for i := 0; i+4 <= len(a.Data); i += 4 {
		if word(i)&0xfffffc1f != 0xd61f0000 { // br
			continue
		}
		var sum, load uint32
		from, count := int64(-1), 0
		reg, base, index := word(i)>>5&31, uint32(32), uint32(32)
		for k := i - 4; k >= max(0, i-64) && count == 0; k -= 4 {
			w := word(k)
			switch d := w & 31; {
			case sum == 0 && d == reg && (w&0xffe00000 == 0x8b200000 || w&0xffe00000 == 0x8b000000): // add
				sum, base, index = w, w>>5&31, w>>16&31
			case sum != 0 && from < 0 && d == base && w&0x9f000000 == 0x10000000: // adr
				from = int64(k) + int64(int32(w<<8)>>13)*4
			case sum != 0 && load == 0 && d == index && w&0x3f200c00 == 0x38200800 && w>>22&3 != 0: // ldrb, ldrh, ldr, ldrsw
				load = w
			case load != 0 && w&0xff00001f == 0x7100001f && w>>22&1 == 0: // cmp
				if next := word(k + 4); next&0xff00001f == 0x54000008 { // b.hi
					count = int(w>>10&0xfff) + 1
				}
			case w&0x7c000000 == 0x14000000 || w&0xfe000000 == 0xd6000000:
				k = 0
			}
		}
		table, start := a.tableAt(load >> 5 & 31)
		if count == 0 || from < 0 || load == 0 || table == nil {
			return nil
		}
		size := 1 << (load >> 30)
		shift, option := sum>>10&7, sum>>13&7
		if sum&0x00200000 == 0 {
			shift, option = sum>>10&63, 3
		}
		for n := range count {
			at := start + int64(n*size)
			if at < 0 || at+int64(size) > int64(len(table.Data)) {
				return nil
			}
			v := int64(0)
			for b := range size {
				v |= int64(table.Data[at+int64(b)]) << (8 * b)
			}
			if option >= 4 || load>>22&3 == 2 { // signed
				bits := 64 - 8*min(size, 1<<(option&3))
				v = v << bits >> bits
			}
			to := from + v<<shift
			if to < 0 || to >= int64(len(a.Data)) || to&3 != 0 {
				return nil
			}
			out = append(out, to)
		}
	}
	return out
}

// tableAt finds the constant whose address a register has, if it's the only one
// that the function puts there.
func (a *Atom) tableAt(reg uint32) (t *Atom, start int64) {
	for _, r := range a.Relocs {
		if r.Kind != PageOff12 || r.Sym.Atom == nil || r.Sym.Atom.Kind != ROData {
			continue
		}
		if w := le.Uint32(a.Data[r.Off:]); w&31 != reg || w&0x7f800000 != 0x11000000 { // add
			continue
		}
		if to := constant(r, r.Sym); t != nil && (t != r.Sym.Atom || start != to) {
			return nil, 0
		} else {
			t, start = r.Sym.Atom, to
		}
	}
	return t, start
}
