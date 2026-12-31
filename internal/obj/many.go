package obj

import (
	"bytes"
	"debug/elf"
	"errors"
	"fmt"
)

const (
	noSection = 1 << 30 // is added to numbers that mean something else

	// Common is where Symbols puts variables that the linker finds a place for.
	Common = noSection + elf.SHN_COMMON
)

// Symbols is e.Symbols for files with any number of sections. From 65,280 on,
// their numbers are in a table of their own.
func Symbols(e *elf.File) ([]elf.Symbol, error) {
	syms, err := e.Symbols()
	if err != nil {
		return nil, err
	}
	var large []byte
	if t := e.SectionByType(elf.SHT_SYMTAB_SHNDX); t != nil {
		if large, err = t.Data(); err != nil {
			return nil, err
		}
	}
	for i := range syms {
		s := &syms[i]
		if s.Section < elf.SHN_LORESERVE {
			continue
		}
		if s.Section != elf.SHN_XINDEX {
			s.Section += noSection
			continue
		}
		at := 4 * (i + 1) // Symbols() leaves out the null symbol
		if at+4 > len(large) || int(le.Uint32(large[at:])) >= len(e.Sections) {
			return nil, fmt.Errorf("no section for the symbol %s", s.Name)
		}
		s.Section = elf.SectionIndex(le.Uint32(large[at:]))
	}
	return syms, nil
}

// Spread moves the sections of an ELF object apart, which all start at 0. It
// returns a copy, with other values for the symbols that the debug information's
// relocations refer to, and the symbols as they were.
func Spread(b []byte, to func(i int, s *elf.Section) uint64) ([]byte, []elf.Symbol, error) {
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, nil, err
	}
	syms, err := Symbols(e)
	if err != nil {
		return nil, nil, err
	}
	tab := e.SectionByType(elf.SHT_SYMTAB)
	if tab.Offset+uint64(len(syms)+1)*elf.Sym64Size > uint64(len(b)) {
		return nil, nil, errors.New("no symbol table")
	}
	b = bytes.Clone(b)
	for i, s := range syms {
		if s.Section == elf.SHN_UNDEF || int(s.Section) >= len(e.Sections) {
			continue
		}
		at := b[tab.Offset+uint64(i+1)*elf.Sym64Size:]
		le.PutUint64(at[8:], s.Value+to(int(s.Section), e.Sections[s.Section]))
		if s.Section >= elf.SHN_LORESERVE {
			le.PutUint16(at[6:], 1) // debug/elf leaves out relocations to the others
		}
	}
	return b, syms, nil
}
