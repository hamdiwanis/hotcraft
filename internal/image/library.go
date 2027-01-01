package image

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type Library struct {
	Names     map[string]bool   // symbols that others can use
	Exports   map[string]bool   // symbols it has that another module's may take the place of
	Slots     map[string]uint64 // where the loader wrote the address of a symbol it uses, as linked
	Threads   map[string]uint64 // where it wrote the module and the offset of a thread-local
	Found     map[string]uint64 // arm64: or what finds it
	Symbolic  bool
	StaticTLS bool // its thread-locals are at the same offset in all threads
}

func empty(path string) *Image {
	return &Image{Path: path, Globals: map[string]Sym{}, Library: Library{Names: map[string]bool{}, Exports: map[string]bool{}, Slots: map[string]uint64{}, Threads: map[string]uint64{}, Found: map[string]uint64{}}}
}

func Stripped(path string) *Image {
	if obj.Regular(path) != nil {
		return nil
	}
	im := empty(path)
	if m, err := mac.Open(path); err == nil {
		m.Close()
		im.Bare = true
		return im
	}
	e, err := elf.Open(path)
	if err != nil {
		return nil
	}
	defer e.Close()
	im.Bare, im.Static = true, static(e)
	im.readDynamic(e)
	return im
}

func (im *Image) readDynamic(e *elf.File) error {
	l := &im.Library
	syms, err := e.DynamicSymbols()
	if err != nil {
		return nil // a static program has none
	}
	flags, _ := e.DynValue(elf.DT_FLAGS)
	old, _ := e.DynValue(elf.DT_SYMBOLIC)
	l.Symbolic = len(old) > 0
	for _, f := range flags {
		l.Symbolic = l.Symbolic || f&uint64(elf.DF_SYMBOLIC) != 0
		l.StaticTLS = l.StaticTLS || f&uint64(elf.DF_STATIC_TLS) != 0
	}
	for _, s := range syms {
		if s.Section != elf.SHN_UNDEF {
			l.Names[s.Name] = true
			if elf.ST_VISIBILITY(s.Other) == elf.STV_DEFAULT && !l.Symbolic {
				l.Exports[s.Name] = true
			}
		}
	}
	for _, s := range e.Sections {
		if s.Type != elf.SHT_RELA || int(s.Link) >= len(e.Sections) || e.Sections[s.Link].Type != elf.SHT_DYNSYM {
			continue
		}
		b, err := s.Data()
		if err != nil {
			return err
		}
		for le := binary.LittleEndian; len(b) >= 24; b = b[24:] {
			at, info := le.Uint64(b), le.Uint64(b[8:])
			n := info >> 32
			if n > uint64(len(syms)) {
				continue
			}
			// On arm64, linkers don't always say so in the flags.
			if e.Machine == elf.EM_AARCH64 && elf.R_AARCH64(uint32(info)) == elf.R_AARCH64_TLS_TPREL64 && (n == 0 || syms[n-1].Section != elf.SHN_UNDEF) {
				l.StaticTLS = true
			}
			if n == 0 {
				continue
			}
			name := syms[n-1].Name
			switch kind := uint32(info); {
			case e.Machine == elf.EM_X86_64 && (elf.R_X86_64(kind) == elf.R_X86_64_GLOB_DAT || elf.R_X86_64(kind) == elf.R_X86_64_JMP_SLOT),
				e.Machine == elf.EM_AARCH64 && (elf.R_AARCH64(kind) == elf.R_AARCH64_GLOB_DAT || elf.R_AARCH64(kind) == elf.R_AARCH64_JUMP_SLOT):
				l.Slots[name] = at
			case e.Machine == elf.EM_X86_64 && elf.R_X86_64(kind) == elf.R_X86_64_DTPMOD64,
				e.Machine == elf.EM_AARCH64 && elf.R_AARCH64(kind) == elf.R_AARCH64_TLS_DTPMOD64:
				l.Threads[name] = at
			case e.Machine == elf.EM_AARCH64 && elf.R_AARCH64(kind) == elf.R_AARCH64_TLSDESC:
				l.Found[name] = at
			}
		}
	}
	return nil
}

// Imports reports whether a library may use something from another file by name.
func Imports(library, name string) bool {
	if obj.Regular(library) != nil {
		return true
	}
	if e, err := elf.Open(library); err == nil {
		defer e.Close()
		syms, err := e.DynamicSymbols()
		return err != nil && !errors.Is(err, elf.ErrNoSymbols) || slices.ContainsFunc(syms, func(s elf.Symbol) bool { return s.Section == elf.SHN_UNDEF && s.Name == name })
	}
	m, err := mac.Open(library)
	if err != nil {
		return true
	}
	defer m.Close()
	if d := m.Dysymtab; d != nil && m.Symtab != nil && uint64(d.Iundefsym)+uint64(d.Nundefsym) > uint64(len(m.Symtab.Syms)) {
		return true
	}
	names, err := m.ImportedSymbols()
	return err != nil || slices.Contains(names, name)
}

// Same reports whether what a library can't change in memory is what its file
// has. read gets addresses as they are in the file.
func Same(path string, read func(at, n uint64) ([]byte, error)) (bool, error) {
	if obj.Regular(path) != nil {
		return false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, nil
	}
	defer f.Close()
	type piece struct {
		io.ReaderAt
		at, size uint64
	}
	var fixed []piece
	if e, err := elf.NewFile(f); err == nil {
		for _, p := range e.Progs {
			if p.Type == elf.PT_LOAD && p.Flags&elf.PF_W == 0 {
				fixed = append(fixed, piece{p, p.Vaddr, p.Filesz})
			}
		}
	} else if m, err := mac.NewFile(f); err == nil && m.Section("__text") != nil && m.Segment("__TEXT") != nil {
		// The header has a number that each build changes.
		fixed = []piece{{f, m.Segment("__TEXT").Addr, uint64(32 + m.Cmdsz)}, {m.Section("__text"), m.Section("__text").Addr, m.Section("__text").Size}}
	}
	for _, p := range fixed {
		for off := uint64(0); off < p.size; off += 1 << 20 {
			want := make([]byte, min(p.size-off, 1<<20))
			if _, err := p.ReadAt(want, int64(off)); err != nil {
				return false, nil
			}
			got, err := read(p.at+off, uint64(len(want)))
			if err != nil || !bytes.Equal(got, want) {
				return false, err
			}
		}
	}
	return len(fixed) > 0, nil
}

// Needs returns the libraries that a program or library was linked with, as it
// names them, and the name that others know it by.
func Needs(path string) (names []string, own string) {
	if obj.Regular(path) != nil {
		return nil, ""
	}
	if e, err := elf.Open(path); err == nil {
		defer e.Close()
		names, _ = e.ImportedLibraries()
		if n, _ := e.DynString(elf.DT_SONAME); len(n) > 0 {
			own = n[0]
		}
	} else if m, err := mac.Open(path); err == nil {
		defer m.Close()
		names, _ = m.ImportedLibraries()
	}
	return names, own
}
