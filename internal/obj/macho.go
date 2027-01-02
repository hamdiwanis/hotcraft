package obj

import (
	"bytes"
	"debug/macho"
	"fmt"
	"sort"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/shared"
)

// Mach-O section types and symbol bits that debug/macho has no names for.
const (
	sTypeMask    = 0xff
	sZeroFill    = 0x1
	sCStrings    = 0x2
	sModInit     = 0x9
	sGBZeroFill  = 0xc
	sTLSRegular  = 0x11
	sTLSZeroFill = 0x12
	sTLSVars     = 0x13
	sPureCode    = 0x80000000

	nStab    = 0xe0
	nType    = 0x0e
	nExt     = 0x01
	nPext    = 0x10
	nSect    = 0x0e
	nWeakDef = 0x80
	nWeakRef = 0x40

	typeHash = 0xc105cafe // clang's -fsanitize=function puts this and a hash before functions
)

type machoSection struct {
	*macho.Section
	atoms []*Atom // by address
	addrs []uint64
}

// at returns the atom that covers addr, and the offset in it.
func (s *machoSection) at(addr uint64) (*Atom, uint64) {
	i := sort.Search(len(s.addrs), func(i int) bool { return s.addrs[i] > addr }) - 1
	if i < 0 {
		return nil, 0
	}
	return s.atoms[i], addr - s.addrs[i]
}

// private reports whether a symbol is one the compiler numbers per file.
func private(name string) bool {
	return strings.HasPrefix(name, "l") || strings.HasPrefix(name, "L") || strings.HasPrefix(name, "GCC_except_table") ||
		strings.HasPrefix(name, "___asan_global_") || strings.HasPrefix(name, "___asan_binder_") || literal.MatchString(name)
}

// readMachO splits each section into atoms at its symbols, as the linker
// does (MH_SUBSECTIONS_VIA_SYMBOLS).
func (f *File) readMachO(b []byte) error {
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if m.Cpu != macho.CpuArm64 {
		return fmt.Errorf("unsupported CPU %v", m.Cpu)
	}
	f.arm64 = true
	if m.Symtab == nil {
		return fmt.Errorf("no symbol table")
	}
	f.MachO = true
	secs := make([]*machoSection, len(m.Sections))
	for i, s := range m.Sections {
		if s.Seg == "__DWARF" || s.Seg == "__LD" || s.Name == "__eh_frame" || s.Flags&0x02000000 != 0 {
			continue
		}
		secs[i] = &machoSection{Section: s}
	}
	bySec := make([][]macho.Symbol, len(secs))
	for _, s := range m.Symtab.Syms {
		if s.Type&nStab == 0 && s.Type&nType == nSect && s.Sect > 0 && int(s.Sect) <= len(secs) && secs[s.Sect-1] != nil {
			bySec[s.Sect-1] = append(bySec[s.Sect-1], s)
		}
	}
	for i, s := range secs {
		if s == nil || s.Size == 0 {
			continue
		}
		var data []byte
		var kind Kind
		switch t := s.Flags & sTypeMask; {
		case t == sZeroFill || t == sGBZeroFill:
			kind = BSS
		case t == sTLSVars || t == sTLSRegular || t == sTLSZeroFill:
			kind = TLS
		case t == sModInit || s.Name == "__init_offsets":
			kind = Init
		case s.Flags&sPureCode != 0:
			kind = Text
		case s.Seg == "__TEXT" || s.Name == "__const":
			kind = ROData
		default:
			kind = Data
		}
		if t := s.Flags & sTypeMask; t != sZeroFill && t != sGBZeroFill && t != sTLSZeroFill {
			if data, err = s.Data(); err != nil {
				return err
			}
		}
		cuts := map[uint64]bool{s.Addr: true}
		for _, y := range bySec[i] {
			if y.Value < s.Addr {
				return fmt.Errorf("the symbol %s isn't in its section %s", y.Name, s.Name)
			}
			cuts[y.Value] = true
		}
		for a := range cuts {
			if a < s.Addr+s.Size {
				s.addrs = append(s.addrs, a)
			}
		}
		sort.Slice(s.addrs, func(i, j int) bool { return s.addrs[i] < s.addrs[j] })
		lead := func(a uint64) uint64 {
			if off := a - s.Addr; kind == Text && off >= 8 && le.Uint32(data[off-8:]) == typeHash {
				return 8
			}
			return 0
		}
		for j, a := range s.addrs {
			end := s.Addr + s.Size
			if j+1 < len(s.addrs) {
				end = s.addrs[j+1] - lead(s.addrs[j+1])
			}
			at := &Atom{Section: s.Name, Kind: kind, Size: end - a, Addr: a, CStrings: s.Flags&sTypeMask == sCStrings}
			// The section's alignment, or less if the address shows less.
			at.Align = uint64(1) << min(s.Align, 31)
			for at.Align > 1 && a%at.Align != 0 {
				at.Align /= 2
			}
			if data != nil {
				at.Lead = bytes.Clone(data[a-s.Addr-lead(a) : a-s.Addr])
				at.Data = bytes.Clone(data[a-s.Addr : end-s.Addr])
			}
			at.at = func(off uint64) (*Atom, uint64) { return s.at(a + off) }
			s.atoms = append(s.atoms, at)
			f.Atoms = append(f.Atoms, at)
		}
	}

	refs := make([]*Sym, len(m.Symtab.Syms))
	for i, s := range m.Symtab.Syms {
		n := &Sym{Name: shared.String(s.Name), Global: s.Type&nExt != 0, Hidden: s.Type&nPext != 0}
		refs[i] = n
		if s.Type&nStab != 0 {
			continue
		}
		if s.Type&nType != nSect {
			n.Weak = s.Desc&nWeakRef != 0
			if s.Type&nType == 0 && s.Value != 0 { // a C tentative definition
				a := &Atom{Section: Tentative, Kind: BSS, Align: 1 << (s.Desc >> 8 & 15), Size: s.Value, Names: []*Sym{n}}
				n.Atom = a
				f.Atoms = append(f.Atoms, a)
				f.Defs[s.Name] = n
			}
			continue
		}
		n.Weak = s.Desc&nWeakDef != 0
		if s.Sect == 0 || int(s.Sect) > len(secs) {
			return fmt.Errorf("the symbol %s has no section", s.Name)
		}
		sec := secs[s.Sect-1]
		if sec == nil || len(sec.addrs) == 0 {
			continue
		}
		n.Atom, n.Off = sec.at(s.Value)
		if !n.Global && private(s.Name) {
			n.Name = ""
			continue
		}
		f.Defs[s.Name] = n
		if n.Off == 0 {
			n.Atom.Names = append(n.Atom.Names, n)
		}
	}

	f.places.find = func(addr uint64) (*Atom, uint64) {
		for _, s := range secs {
			if s != nil && addr >= s.Addr && addr < s.Addr+s.Size {
				return s.at(addr)
			}
		}
		return nil, addr
	}
	if s := m.Section("__debug_addr"); s != nil {
		f.places.table, _ = s.Data()
	}
	f.Sections = func() ([]DebugSection, error) {
		m, err := mac.Open(f.Path)
		if err != nil {
			return nil, err
		}
		defer m.Close()
		return debugMachO(m, secs, refs)
	}
	for _, s := range secs {
		if s == nil || len(s.addrs) == 0 {
			continue
		}
		var add int64
		var sub *Sym
		for _, r := range s.Relocs {
			if r.Type == 10 { // ARM64_RELOC_ADDEND: for the next one
				add = int64(int32(r.Value<<8) >> 8)
				continue
			}
			a, off := s.at(s.Addr + uint64(r.Addr))
			if n := max(uint64(1)<<r.Len, 4); off+n > uint64(len(a.Data)) || r.Extern && int(r.Value) >= len(refs) || !r.Extern && (r.Value == 0 || int(r.Value) > len(secs)) {
				return fmt.Errorf("a relocation of %s refers to something that isn't there", s.Name)
			}
			out := Reloc{Off: off, Add: add}
			add = 0
			if r.Extern {
				out.Sym = refs[r.Value]
			}
			switch r.Type {
			case 0: // UNSIGNED: the addend is in place
				inline := int64(0)
				if r.Len == 3 {
					inline = int64(le.Uint64(a.Data[off:]))
					clear(a.Data[off : off+8])
				} else {
					inline = int64(int32(le.Uint32(a.Data[off:])))
					clear(a.Data[off : off+4])
				}
				if !r.Extern { // an address in this file
					t := secs[r.Value-1]
					if t == nil || len(t.addrs) == 0 {
						return fmt.Errorf("relocation in %s to a section hotcraft skips", s.Name)
					}
					out.Sym = &Sym{}
					out.Sym.Atom, out.Sym.Off = t.at(uint64(inline))
					inline = 0
				}
				out.Add += inline
				switch {
				case sub != nil && r.Len == 3:
					out.Kind, out.Sub = Diff64, sub
				case sub != nil:
					out.Kind, out.Sub = Diff32, sub
				case r.Len == 3:
					out.Kind = Abs64
				default:
					return fmt.Errorf("32-bit absolute relocation in %s", s.Name)
				}
				sub = nil
			case 1: // SUBTRACTOR: pairs with the next one
				sub = out.Sym
				continue
			case 2:
				out.Kind = Call26
			case 3:
				out.Kind = Page21
			case 4:
				out.Kind = PageOff12
			case 5, 8: // a thread-local's descriptor is reached like a GOT slot
				out.Kind = GOTPage21
			case 6, 9:
				out.Kind = GOTPageOff12
			case 7:
				out.Kind = GOTPCRel32
				clear(a.Data[off : off+4]) // how far the place is from the start of its section
			default:
				return fmt.Errorf("unsupported relocation type %d in %s", r.Type, s.Name)
			}
			out.ThreadLocal = r.Type == 8 || r.Type == 9
			a.Relocs = append(a.Relocs, out)
		}
	}
	for _, s := range secs {
		if s != nil {
			for _, a := range s.atoms {
				sort.SliceStable(a.Relocs, func(i, j int) bool { return a.Relocs[i].Off < a.Relocs[j].Off })
			}
		}
	}
	if err := f.readCompactUnwind(m, secs, refs); err != nil {
		return err
	}
	for a, fr := range f.readUnwind(m, refs) {
		if fr != nil && len(f.Frames[a]) == 0 {
			f.Frames[a] = []*Frame{fr}
		}
		a.NoUnwind = len(f.Frames[a]) == 0
	}
	return nil
}

// readUnwind reads the DWARF unwind information that a file has for functions
// with an unusual frame, or that sign return addresses. What it can't read is
// nil.
func (f *File) readUnwind(m *macho.File, refs []*Sym) map[*Atom]*Frame {
	s := m.Section("__eh_frame")
	if s == nil {
		return nil
	}
	b, err := s.Data()
	if err != nil {
		return nil
	}
	at := map[uint64]*Sym{}
	for i, r := range s.Relocs {
		if r.Extern && r.Type == 7 { // POINTER_TO_GOT
			at[uint64(r.Addr)] = refs[r.Value]
		} else if r.Extern && r.Type == 0 && r.Len == 3 && i > 0 && s.Relocs[i-1].Extern && s.Relocs[i-1].Type == 1 { // UNSIGNED after SUBTRACTOR
			from, to := m.Symtab.Syms[s.Relocs[i-1].Value], m.Symtab.Syms[r.Value]
			add := s.Addr + uint64(r.Addr) + le.Uint64(b[r.Addr:]) - from.Value
			if a, off := f.places.find(to.Value + add); a != nil {
				at[uint64(r.Addr)] = &Sym{Atom: a, Off: off}
			}
		}
	}
	const plain, handled = "\x01zR\x00\x01\x78\x1e\x01\x10\x0c\x1f", "\x01zPLR\x00\x01\x78\x1e\x07\x9b....\x10\x10\x0c\x1f"
	out, personality, cies := map[*Atom]*Frame{}, map[uint64]*Sym{}, map[*Sym]*Record{}
	for o := uint64(0); o+8 <= uint64(len(b)); {
		end := o + 4 + uint64(le.Uint32(b[o:]))
		if end < o+20 || end > uint64(len(b)) {
			break
		}
		rec, id := b[o:end], uint64(le.Uint32(b[o+4:]))
		if id == 0 {
			head := string(bytes.TrimRight(rec[8:], "\x00"))
			if head == plain {
				personality[o] = nil
			} else if p := at[o+19]; p != nil && len(head) == len(handled) && head[:11]+"...."+head[15:] == handled {
				personality[o] = p
			}
		} else if fn := at[o+8]; fn != nil {
			out[fn.Atom] = nil
			if p, ok := personality[o+4-id]; ok && fn.Off == 0 && len(rec) > 24 && 25+int(rec[24]) <= len(rec) {
				out[fn.Atom] = makeFrame(fn, le.Uint64(rec[16:]), p, at[o+25], rec[25+int(rec[24]):], cies)
			}
		}
		o = end
	}
	return out
}

// readCompactUnwind turns Apple's compact unwind entries into DWARF ones,
// which is what a program can register at run time.
func (f *File) readCompactUnwind(m *macho.File, secs []*machoSection, refs []*Sym) error {
	var cu *macho.Section
	for _, s := range m.Sections {
		if s.Name == "__compact_unwind" {
			cu = s
		}
	}
	if cu == nil {
		return nil
	}
	b, err := cu.Data()
	if err != nil {
		return err
	}
	at := map[uint32]*Sym{}
	for _, r := range cu.Relocs {
		if r.Type != 0 || r.Len != 3 {
			return fmt.Errorf("unsupported relocation in __compact_unwind")
		}
		if uint64(r.Addr)+8 > uint64(len(b)) || r.Extern && int(r.Value) >= len(refs) || !r.Extern && (r.Value == 0 || int(r.Value) > len(secs)) {
			return fmt.Errorf("a relocation of __compact_unwind refers to something that isn't there")
		}
		if r.Extern {
			at[r.Addr] = refs[r.Value]
			continue
		}
		s := &Sym{}
		if t := secs[r.Value-1]; t != nil && len(t.addrs) > 0 {
			s.Atom, s.Off = t.at(le.Uint64(b[r.Addr:]))
		}
		at[r.Addr] = s
	}
	cies := map[*Sym]*Record{}
	for o := uint32(0); int(o)+32 <= len(b); o += 32 {
		fn := at[o]
		if fn == nil || fn.Atom == nil {
			continue
		}
		size, enc := le.Uint32(b[o+8:]), le.Uint32(b[o+12:])
		pers, lsda := at[o+16], at[o+24]
		cfi, ok := arm64CFI(enc)
		if !ok {
			fn.Atom.NoUnwind = true // unless there is another entry
			continue
		}
		f.Frames[fn.Atom] = append(f.Frames[fn.Atom], makeFrame(fn, uint64(size), pers, lsda, cfi, cies))
	}
	return nil
}

// makeFrame writes the unwind information of a function whose CIE is one of
// makeCIE.
func makeFrame(fn *Sym, size uint64, pers, lsda *Sym, cfi []byte, cies map[*Sym]*Record) *Frame {
	cie := cies[pers]
	if cie == nil {
		cie = makeCIE(pers)
		cies[pers] = cie
	}
	fde := &Record{Data: make([]byte, 24)}
	le.PutUint64(fde.Data[16:], size)
	fde.Relocs = []Reloc{{Off: 8, Kind: Abs64, Sym: fn}}
	if pers != nil {
		fde.Data = append(fde.Data, 8)
		if lsda != nil {
			fde.Relocs = append(fde.Relocs, Reloc{Off: 25, Kind: Abs64, Sym: lsda})
		}
		fde.Data = append(fde.Data, make([]byte, 8)...)
	} else {
		fde.Data = append(fde.Data, 0)
	}
	fde.Data = finish(append(fde.Data, cfi...))
	return &Frame{Func: fn.Atom, CIE: cie, FDE: fde}
}

// finish pads a record and fills in its length.
func finish(b []byte) []byte {
	for len(b)%8 != 0 {
		b = append(b, 0) // DW_CFA_nop
	}
	le.PutUint32(b, uint32(len(b)-4))
	return b
}

// makeCIE describes an arm64 function's entry. Pointers are absolute.
func makeCIE(pers *Sym) *Record {
	r := &Record{Data: make([]byte, 8)}
	r.Data = append(r.Data, 1) // version
	aug := []byte{0}           // FDE pointers: absolute
	if pers == nil {
		r.Data = append(r.Data, "zR\x00"...)
	} else {
		r.Data = append(r.Data, "zPLR\x00"...)
		aug = append(make([]byte, 9), 0, 0)
	}
	r.Data = append(r.Data, 1, 0x78, 30) // code align 1, data align -8, return address in lr
	r.Data = append(r.Data, byte(len(aug)))
	if pers != nil {
		r.Relocs = []Reloc{{Off: uint64(len(r.Data)) + 1, Kind: Abs64, Sym: pers}}
	}
	r.Data = append(r.Data, aug...)
	r.Data = finish(append(r.Data, 0x0c, 31, 0)) // CFA = sp
	return r
}

// arm64CFI translates a compact encoding into DWARF call frame instructions
// that hold for the whole function body.
func arm64CFI(enc uint32) ([]byte, bool) {
	switch enc & 0x0f000000 {
	case 0x02000000: // no frame: the return address is still in lr
		return append([]byte{0x0c, 31}, uleb(uint64(enc>>12&0xfff)*16)...), true
	case 0x04000000: // x29 points at the saved x29, x30
		out := []byte{0x0c, 29, 16, 0x80 | 29, 2, 0x80 | 30, 1}
		slot := uint64(3)
		for i, reg := range []byte{19, 21, 23, 25, 27, 72, 74, 76, 78} {
			bit := uint32(1) << i
			if i >= 5 {
				bit = 0x100 << (i - 5)
			}
			if enc&bit == 0 {
				continue
			}
			for _, r := range []byte{reg, reg + 1} {
				if r < 64 {
					out = append(out, 0x80|r)
				} else {
					out = append(out, 0x05, r) // DW_CFA_offset_extended
				}
				out = append(out, uleb(slot)...)
				slot++
			}
		}
		return out, true
	}
	return nil, false
}

func uleb(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}
