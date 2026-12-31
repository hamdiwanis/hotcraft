package debug

import (
	"debug/dwarf"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// lists writes DWARF 5 lists of ranges or locations again, with addresses. In
// Mach-O, they count from the start of a file's code, and its functions move
// apart. addrs are the symbols in .debug_addr, by offset.
func lists(f *link.Loaded, get func(string) []byte, addrs map[int]*obj.Sym, name string) ([]byte, bool) {
	const head = 12
	b, place := get(name), name == ".debug_loclists"
	r := &reader{b: b}
	size, version, address := le.Uint32(r.skip(4)), le.Uint16(r.skip(2)), le.Uint16(r.skip(2))
	n := int(le.Uint32(r.skip(4)))
	if r.bad || int(size)+4 != len(b) || version != 5 || address != 8 || n == 0 || head+4*n > len(b) {
		return nil, false
	}
	first := base(get, addrs)
	pieces := map[*obj.Atom]link.Piece{}
	for _, p := range f.Pieces {
		pieces[p.Atom] = p
	}
	indexed := func(i uint64) *obj.Sym { return addrs[head-4+8*int(i)] }
	out := append([]byte(nil), b[:head+4*n]...)
	for i := range n {
		at := head + 4*i
		r.at = head + int(le.Uint32(b[at:]))
		le.PutUint32(out[at:], uint32(len(out)-head))
		from := first
	list:
		for {
			kind := r.skip(1)[0]
			if place && kind == 5 {
				out = append(append(out, kind), r.expression()...)
				continue
			} else if place && kind > 5 {
				kind--
			}
			var s *obj.Sym
			var size uint64
			switch kind {
			case 0:
				break list
			case 1:
				from = indexed(r.uleb())
				continue
			case 3:
				s = indexed(r.uleb())
				size = r.uleb()
			case 4:
				start, end := r.uleb(), r.uleb()
				if size = end - start; from != nil {
					s = from.Next(start)
				}
			default:
				return nil, false
			}
			var where []byte
			if place {
				where = r.expression()
			}
			if r.bad || s == nil {
				return nil, false
			}
			if p, ok := pieces[s.Atom]; ok {
				if kind = 7; place {
					kind = 8
				}
				out = append(uleb(le.AppendUint64(append(out, kind), p.Addr+s.Off), size), where...)
			}
		}
		out = append(out, 0)
	}
	le.PutUint32(out, uint32(len(out)-4))
	return out, true
}

// base returns where the unit's code begins, or nil if it has several parts.
func base(get func(string) []byte, addrs map[int]*obj.Sym) *obj.Sym {
	numbered := append([]byte(nil), get(".debug_addr")...)
	for at := range addrs {
		le.PutUint64(numbered[at:], uint64(at)<<32)
	}
	d, err := dwarf.New(get(".debug_abbrev"), nil, nil, get(".debug_info"), nil, nil, nil, get(".debug_str"))
	if err != nil || d.AddSection(".debug_addr", numbered) != nil || d.AddSection(".debug_str_offsets", get(".debug_str_offsets")) != nil || d.AddSection(".debug_line_str", get(".debug_line_str")) != nil {
		return nil
	}
	cu, err := d.Reader().Next()
	if err != nil || cu == nil {
		return nil
	}
	low, _ := cu.Val(dwarf.AttrLowpc).(uint64)
	return addrs[int(low>>32)]
}

// expression returns a location with its length before it.
func (r *reader) expression() []byte {
	from := r.at
	n := r.uleb()
	if n > uint64(len(r.b)) {
		r.bad = true
		return nil
	}
	r.skip(int(n))
	return r.b[from:r.at]
}
