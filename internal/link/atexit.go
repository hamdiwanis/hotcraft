package link

import "github.com/hamdiwanis/hotcraft/internal/obj"

type spill struct {
	base uint32
	off  int64
}

// arguments returns what the first two arguments of a call in arm64 code are the
// addresses of, or nil for one that it can't tell. A number has no name. Between that call and the code
// that computes them, compilers keep addresses in the frame or in registers.
func arguments(f *obj.File, a *obj.Atom, call uint64) (first, second *obj.Sym) {
	from := uint64(0)
	for _, d := range f.Defs {
		if d.Atom == a && d.Off <= call {
			from = max(from, d.Off)
		}
	}
	at := map[uint64]obj.Reloc{}
	for _, r := range a.Relocs {
		at[r.Off] = r
	}
	number := &obj.Sym{}
	regs, slots := map[uint32]*obj.Sym{}, map[spill]*obj.Sym{}
	set := func(reg uint32, s *obj.Sym) {
		for p := range slots {
			if p.base == reg {
				delete(slots, p)
			}
		}
		delete(regs, reg)
		if s != nil {
			regs[reg] = s
		}
	}
	move := func(load bool, p spill, reg uint32) {
		if load {
			set(reg, slots[p])
		} else {
			slots[p] = regs[reg]
		}
	}
	for off := from; off < call && off+4 <= uint64(len(a.Data)); off += 4 {
		w := le.Uint32(a.Data[off:])
		d, n, m := w&31, w>>5&31, w>>16&31
		if r, ok := at[off]; ok {
			switch r.Kind {
			case obj.Page21, obj.GOTPage21, obj.GOTPageOff12:
				set(d, r.Sym)
				continue
			case obj.PageOff12:
				if w&0x7f800000 == 0x11000000 { // add
					set(d, r.Sym)
					continue
				}
			}
		}
		based := w&0x3a800000 == 0x28800000 || w&0x3b200400 == 0x38000400 // it changes the register that it goes by
		switch {
		case w&0x7f800000 == 0x52800000: // mov of a constant
			set(d, number)
		case w&0xffe0ffe0 == 0xaa0003e0 && m == 31: // mov of 0
			set(d, number)
		case w&0xffe0ffe0 == 0xaa0003e0: // mov
			set(d, regs[m])
		case w&0xff800000 == 0x91000000 && d != 31: // add of a constant, also in an object
			set(d, regs[n])
		case w&0xff800000 == 0xf9000000: // ldr and str
			move(w>>22&1 == 1, spill{n, int64(w >> 10 & 0xfff * 8)}, d)
		case w&0xffa00c00 == 0xf8000000: // ldur and stur
			move(w>>22&1 == 1, spill{n, int64(int32(w<<11) >> 23)}, d)
		case w&0xff800000 == 0xa9000000: // ldp and stp
			p := spill{n, int64(int32(w<<10)>>25) * 8}
			move(w>>22&1 == 1, p, d)
			move(w>>22&1 == 1, spill{n, p.off + 8}, w>>10&31)
		case w&0xfc000000 == 0x94000000 || w&0xfffff000 == 0xd63f0000: // a call
			for r := range uint32(19) {
				set(r, nil)
			}
		case w&0x7c000000 == 0x14000000 || w&0x7e000000 == 0x34000000 || w&0x7e000000 == 0x36000000 || w&0xff000000 == 0x54000000 || w&0xfe000000 == 0xd6000000:
		case w&0x3f000000 == 0x39000000 && w>>22&3 == 0: // other stores
		case w&0x0e000000 == 0x0c000000 && !based: // vectors
		case d == 31 && w&0x3f000000 != 0x11000000 && w&0x3f200000 != 0x0b200000 && !based: // the register that is always 0
		default:
			set(d, nil)
			if w&0x3a000000 == 0x28000000 {
				set(w>>10&31, nil)
			}
			if based {
				set(n, nil)
			}
		}
	}
	return regs[0], regs[1]
}
