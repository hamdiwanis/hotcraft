package image

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// MadeFrom reports whether a unit was linked from this very object file: the
// functions of both are the same, and the constants they use. known is false if
// the program may have something of it that can't be compared.
func (im *Image) MadeFrom(object string, n int) (made, known bool) {
	var u unit
	if n >= 0 {
		u = im.units[n]
	}
	if u.object != "" {
		if fi, err := os.Stat(object); err == nil && u.made != 0 && fi.ModTime().Unix() != u.made {
			return false, true
		}
		return u.object == object || strings.HasSuffix(u.object, "("+filepath.Base(object)+")"), true
	}
	o, err := elf.Open(object)
	if err != nil {
		return false, false
	}
	defer o.Close()
	e, err := elf.Open(im.Path)
	if err != nil {
		return false, false
	}
	defer e.Close()
	syms, _ := obj.Symbols(o)
	var weak []elf.Symbol
	unsure := false
	for _, s := range syms {
		s.Name = mangle.Plain(s.Name)
		kind, bind, t := elf.ST_TYPE(s.Info), elf.ST_BIND(s.Info), im.Globals
		if kind != elf.STT_FUNC && kind != elf.STT_OBJECT || int(s.Section) >= len(o.Sections) || s.Size == 0 {
			continue
		} else if bind == elf.STB_LOCAL {
			t = u.syms
		}
		if y, ok := t[s.Name]; !ok {
			continue
		} else if bind == elf.STB_WEAK {
			weak = append(weak, s)
		} else if kind == elf.STT_OBJECT {
			unsure = true
		} else if !im.sameCode(e, o, syms, s, y) {
			return false, true
		} else {
			made = true
		}
	}
	if made {
		return true, true
	}
	for _, s := range weak { // other files can have them too
		if elf.ST_TYPE(s.Info) != elf.STT_FUNC {
			continue
		}
		y := im.Globals[s.Name]
		if from := im.from(y); from == nil {
			unsure = true
		} else if from.path != u.path || !slices.Equal(from.code, u.code) {
			continue
		} else if !im.sameCode(e, o, syms, s, y) {
			return false, true
		} else {
			made = true
		}
	}
	return made, made || !unsure
}

// from returns the source file that a function is from. Others that have the
// same one come later: they were linked later.
func (im *Image) from(y Sym) *source {
	if i := slices.IndexFunc(im.sources, func(s *source) bool { return within(s.code, y) }); i >= 0 {
		return im.sources[i]
	}
	return nil
}

// sameCode compares a function of an object file with one of the program.
func (im *Image) sameCode(e, o *elf.File, syms []elf.Symbol, s elf.Symbol, y Sym) bool {
	if y.Size != s.Size {
		return false
	}
	is, was := make([]byte, s.Size), make([]byte, s.Size)
	if _, err := o.Sections[s.Section].ReadAt(was, int64(s.Value)); err != nil || !readAt(e, y.Addr, is) {
		return false
	}
	raw, pages := bytes.Clone(is), map[[2]uint64]uint64{}
	for _, r := range relocations(o, s.Section) {
		if r.at < s.Value || r.at+4 > s.Value+s.Size {
			continue
		}
		i := r.at - s.Value
		word := binary.LittleEndian.Uint32(raw[i:])
		to, linked, target := uint64(word), true, [2]uint64{r.sym, uint64(r.add)}
		switch {
		case o.Machine == elf.EM_AARCH64 && elf.R_AARCH64(r.kind) == elf.R_AARCH64_ADR_PREL_PG_HI21:
			if word&0x9f000000 == 0x90000000 {
				pages[target] = (y.Addr+i)&^0xfff + uint64(int64(int32(word<<8)>>13)<<2|int64(word>>29&3))<<12
			} else {
				delete(pages, target) // the linker wrote a shorter form
			}
		case o.Machine == elf.EM_AARCH64:
			to, linked = pages[target]
			to += uint64(word >> 10 & 0xfff << max(scale(elf.R_AARCH64(r.kind)), 0))
		case r.kind == elf.R_X86_64_PC32:
			to = y.Addr + i + 4 + uint64(int32(to))
		}
		if c, in, off, inside := constant(o, syms, r); c != nil && linked {
			b := make([]byte, len(c))
			if !readAt(e, to-uint64(inside), b) {
				return false
			}
			for _, r := range relocations(o, in) { // such as the table of a switch: the linker fills it in
				if from := int64(r.at) - off; from+4 > 0 && from < int64(len(c)) {
					copy(c[max(from, 0):min(from+4, int64(len(c)))], b[max(from, 0):])
				}
			}
			if !bytes.Equal(b, c) {
				return false
			}
		}
		// The linker may also rewrite the instruction around the place.
		for j := i - min(i, 4); j < min(i+8, s.Size); j++ {
			is[j], was[j] = 0, 0
		}
	}
	return bytes.Equal(is, was)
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

// scale returns the power of two that the low half of an arm64 address is
// divided by in the instruction, or -1 if the relocation isn't for one.
func scale(kind elf.R_AARCH64) int {
	if kind == elf.R_AARCH64_ADD_ABS_LO12_NC {
		return 0
	}
	return slices.Index([]elf.R_AARCH64{elf.R_AARCH64_LDST8_ABS_LO12_NC, elf.R_AARCH64_LDST16_ABS_LO12_NC, elf.R_AARCH64_LDST32_ABS_LO12_NC, elf.R_AARCH64_LDST64_ABS_LO12_NC, elf.R_AARCH64_LDST128_ABS_LO12_NC}, kind)
}

// constant returns the constant that a reference is to, the place in its section
// where that starts, and how far behind that the reference is. If the linker
// doesn't merge the section, nothing says where a constant without a size ends.
func constant(o *elf.File, syms []elf.Symbol, r relocation) (b []byte, in elf.SectionIndex, from, inside int64) {
	if r.sym == 0 || r.sym > uint64(len(syms)) {
		return nil, 0, 0, 0
	}
	y := syms[r.sym-1]
	at := int64(y.Value) + r.add
	switch {
	case o.Machine == elf.EM_AARCH64 && scale(elf.R_AARCH64(r.kind)) >= 0:
	case o.Machine == elf.EM_X86_64 && r.kind == elf.R_X86_64_PC32:
		at += 4
	case o.Machine == elf.EM_X86_64 && (r.kind == elf.R_X86_64_32 || r.kind == elf.R_X86_64_32S):
	default:
		return nil, 0, 0, 0
	}
	if y.Section == elf.SHN_UNDEF || int(y.Section) >= len(o.Sections) || !strings.HasPrefix(o.Sections[y.Section].Name, ".rodata") {
		return nil, 0, 0, 0
	}
	s := o.Sections[y.Section]
	b, err := s.Data()
	merged := s.Flags&elf.SHF_MERGE != 0
	if from = at; merged && elf.ST_TYPE(y.Info) != elf.STT_SECTION {
		from = int64(y.Value)
	}
	if err != nil || from < 0 || from >= int64(len(b)) {
		return nil, 0, 0, 0
	}
	switch b = b[from:]; {
	case merged:
		b = obj.Merged(b, from, int64(s.Entsize), s.Flags&elf.SHF_STRINGS != 0)
	case y.Size > 0:
		b = b[:min(uint64(len(b)), y.Size)]
	}
	return b, y.Section, from, at - from
}
