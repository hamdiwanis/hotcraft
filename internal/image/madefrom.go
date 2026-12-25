package image

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"path/filepath"
	"strings"
)

// MadeFrom reports whether a unit was linked from this very object file: the
// functions of both are the same, and the constants they use.
func (im *Image) MadeFrom(object string, unit int) bool {
	var locals map[string]Sym
	if unit >= 0 {
		u := im.units[unit]
		if u.object != "" {
			return u.object == object || strings.HasSuffix(u.object, "("+filepath.Base(object)+")")
		}
		locals = u.syms
	}
	o, err := elf.Open(object)
	if err != nil {
		return false
	}
	defer o.Close()
	e, err := elf.Open(im.Path)
	if err != nil {
		return false
	}
	defer e.Close()
	syms, _ := o.Symbols()
	same := 0
	for _, s := range syms {
		// Any file can have the weak ones.
		if elf.ST_TYPE(s.Info) != elf.STT_FUNC || elf.ST_BIND(s.Info) == elf.STB_WEAK || int(s.Section) >= len(o.Sections) || s.Size == 0 {
			continue
		}
		t := im.Globals
		if elf.ST_BIND(s.Info) == elf.STB_LOCAL {
			t = locals
		}
		y, ok := t[s.Name]
		if !ok {
			continue
		}
		if y.Size != s.Size {
			return false
		}
		is, was := make([]byte, s.Size), make([]byte, s.Size)
		if _, err := o.Sections[s.Section].ReadAt(was, int64(s.Value)); err != nil || !readAt(e, y.Addr, is) {
			return false
		}
		raw := bytes.Clone(is)
		for _, r := range relocations(o, s.Section) {
			if r.at < s.Value || r.at+4 > s.Value+s.Size {
				continue
			}
			i := r.at - s.Value
			if c := constant(o, syms, r); c != nil {
				to := uint64(binary.LittleEndian.Uint32(raw[i:]))
				if r.kind == elf.R_X86_64_PC32 {
					to = y.Addr + i + 4 + uint64(int32(to))
				}
				b := make([]byte, len(c))
				if !readAt(e, to, b) || !bytes.Equal(b, c) {
					return false
				}
			}
			// The linker may also rewrite the instruction around the place.
			for j := i - min(i, 4); j < min(i+8, s.Size); j++ {
				is[j], was[j] = 0, 0
			}
		}
		if !bytes.Equal(is, was) {
			return false
		}
		same++
	}
	return same > 0
}

func readAt(e *elf.File, addr uint64, b []byte) bool {
	for _, s := range e.Sections {
		if s.Type == elf.SHT_PROGBITS && s.Flags&elf.SHF_ALLOC != 0 && addr >= s.Addr && addr < s.Addr+s.Size {
			_, err := s.ReadAt(b, int64(addr-s.Addr))
			return err == nil
		}
	}
	return false
}

type relocation struct {
	at, sym uint64
	kind    elf.R_X86_64
	add     int64
}

func relocations(o *elf.File, section elf.SectionIndex) []relocation {
	var out []relocation
	for _, s := range o.Sections {
		if s.Type != elf.SHT_RELA || s.Info != uint32(section) {
			continue
		}
		le := binary.LittleEndian
		for b, _ := s.Data(); len(b) >= 24; b = b[24:] {
			info := le.Uint64(b[8:])
			out = append(out, relocation{le.Uint64(b), info >> 32, elf.R_X86_64(uint32(info)), int64(le.Uint64(b[16:]))})
		}
	}
	return out
}

func constant(o *elf.File, syms []elf.Symbol, r relocation) []byte {
	if o.Machine != elf.EM_X86_64 || r.sym == 0 || r.sym > uint64(len(syms)) {
		return nil
	}
	y := syms[r.sym-1]
	off := int64(y.Value) + r.add
	switch r.kind {
	case elf.R_X86_64_PC32:
		off += 4
	case elf.R_X86_64_32, elf.R_X86_64_32S:
	default:
		return nil
	}
	if y.Section == elf.SHN_UNDEF || int(y.Section) >= len(o.Sections) || !strings.HasPrefix(o.Sections[y.Section].Name, ".rodata") {
		return nil
	}
	b, err := o.Sections[y.Section].Data()
	if err != nil || off < 0 || off >= int64(len(b)) {
		return nil
	}
	b = b[off:]
	if i := bytes.IndexByte(b, 0); i >= 0 && y.Size == 0 {
		return b[:i+1]
	}
	if y.Size > 0 {
		return b[:min(uint64(len(b)), y.Size)]
	}
	return b
}
