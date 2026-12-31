package obj

import (
	"debug/elf"
	"debug/macho"
	"fmt"
	"strings"
)

type DebugSection struct {
	Name   string // as in ELF
	Data   []byte
	Relocs []DebugReloc
}

type DebugReloc struct {
	Off     uint64
	Size    int
	Sym     *Sym // nil for an offset in another section
	Section int
	Add     int64
	TLS     bool
}

// Next returns the place d bytes after s, which can be in another atom.
func (s *Sym) Next(d uint64) *Sym {
	off := s.Off + d
	if s.Atom != nil && s.Atom.at != nil {
		if a, o := s.Atom.at(d + s.Off); a != nil {
			return &Sym{Atom: a, Off: o}
		}
	}
	return &Sym{Name: s.Name, Atom: s.Atom, Off: off}
}

func isDebug(name string) bool { return strings.HasPrefix(name, ".debug_") }

func debugELF(e *elf.File, syms []elf.Symbol, refs []*Sym) ([]DebugSection, error) {
	var out []DebugSection
	index := map[int]int{}
	for i, s := range e.Sections {
		if !isDebug(s.Name) {
			continue
		}
		b, err := s.Data()
		if err != nil {
			return nil, err
		}
		index[i] = len(out)
		out = append(out, DebugSection{Name: s.Name, Data: b})
	}
	for _, s := range e.Sections {
		i, ok := index[int(s.Info)]
		if s.Type != elf.SHT_RELA || !ok {
			continue
		}
		d, err := s.Data()
		if err != nil {
			return nil, err
		}
		rs := make([]DebugReloc, 0, len(d)/24)
		for ; len(d) >= 24; d = d[24:] {
			info := le.Uint64(d[8:])
			n := info >> 32
			r := DebugReloc{Off: le.Uint64(d), Add: int64(le.Uint64(d[16:]))}
			if r.Size, r.TLS, ok = debugReloc(e.Machine, uint32(info)); !ok {
				return nil, fmt.Errorf("unsupported relocation %d in %s", uint32(info), out[i].Name)
			}
			if r.Size == 0 || n >= uint64(len(refs)) || r.Off+uint64(r.Size) > uint64(len(out[i].Data)) {
				continue
			}
			r.Sym = refs[n]
			if n > 0 {
				if t, ok := index[int(syms[n-1].Section)]; ok {
					r.Sym, r.Section, r.Add = nil, t, r.Add+int64(syms[n-1].Value)
				}
			}
			rs = append(rs, r)
		}
		out[i].Relocs = rs
	}
	return out, nil
}

func debugReloc(m elf.Machine, t uint32) (size int, tls, ok bool) {
	if m == elf.EM_AARCH64 {
		switch elf.R_AARCH64(t) {
		case elf.R_AARCH64_NONE:
			return 0, false, true
		case elf.R_AARCH64_ABS64:
			return 8, false, true
		case elf.R_AARCH64_ABS32:
			return 4, false, true
		case elf.R_AARCH64_TLS_DTPREL64:
			return 8, true, true
		}
		return 0, false, false
	}
	switch elf.R_X86_64(t) {
	case elf.R_X86_64_NONE:
		return 0, false, true
	case elf.R_X86_64_64:
		return 8, false, true
	case elf.R_X86_64_32:
		return 4, false, true
	case elf.R_X86_64_DTPOFF64:
		return 8, true, true
	case elf.R_X86_64_DTPOFF32:
		return 4, true, true
	}
	return 0, false, false
}

// Mach-O cuts section names off after 16 bytes.
var machoDebug = map[string]string{"__debug_str_offs": ".debug_str_offsets"}

func debugMachO(m *macho.File, secs []*machoSection, refs []*Sym) ([]DebugSection, error) {
	var out []DebugSection
	for _, s := range m.Sections {
		if s.Seg != "__DWARF" || !strings.HasPrefix(s.Name, "__debug_") {
			continue
		}
		name := machoDebug[s.Name]
		if name == "" {
			name = "." + strings.TrimPrefix(s.Name, "__")
		}
		b, err := s.Data()
		if err != nil {
			return nil, err
		}
		d := DebugSection{Name: name, Data: b}
		for _, r := range s.Relocs {
			end := uint64(r.Addr) + 1<<r.Len
			if r.Type != 0 || r.Len < 2 || end > uint64(len(b)) {
				return nil, fmt.Errorf("unsupported relocation type %d in %s", r.Type, s.Name)
			}
			o := DebugReloc{Off: uint64(r.Addr), Size: 1 << r.Len}
			v := uint64(le.Uint32(b[r.Addr:]))
			if r.Len == 3 {
				v = le.Uint64(b[r.Addr:])
			}
			if r.Extern {
				o.Sym, o.Add = refs[r.Value], int64(v)
			} else {
				o.Sym = &Sym{}
				if t := secs[r.Value-1]; t != nil && len(t.addrs) > 0 {
					o.Sym.Atom, o.Sym.Off = t.at(v)
				}
			}
			d.Relocs = append(d.Relocs, o)
		}
		out = append(out, d)
	}
	return out, nil
}
