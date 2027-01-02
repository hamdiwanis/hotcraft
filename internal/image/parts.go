package image

import (
	"debug/elf"
	"debug/macho"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
)

// Part is a stretch of the program's memory. Addresses are as linked.
type Part struct {
	Name       string
	Addr, Size uint64
	Bytes      []byte // code only
}

func (p Part) holds(addr uint64) bool { return addr >= p.Addr && addr < p.Addr+p.Size }

// Protection bits, as mprotect has them.
const (
	Read  = 1
	Write = 2
	Exec  = 4
)

// Parts is where a program keeps what.
type Parts struct {
	Code    []Part
	Data    []Part // initialised
	Startup []Part // pointers to the functions that run at startup
	Offsets bool   // these are 32-bit offsets from the program's start
	Exports map[string]bool
	Imports map[string]bool // also those that nothing has
	Runtime [][2]uint64     // code that the compiler adds, which uses nothing of the program

	segments []segment
	relro    Part
}

type segment struct {
	Part
	prot int
}

// Prot returns how the memory at addr is protected once the program runs.
func (p *Parts) Prot(addr, page uint64) int {
	r := p.relro
	if from, to := r.Addr&^(page-1), (r.Addr+r.Size)&^(page-1); addr >= from && addr < to {
		return Read
	}
	for _, s := range p.segments {
		if s.holds(addr) {
			return s.prot
		}
	}
	return Read | Write
}

// Parts reads them from the file.
func (im *Image) Parts() (*Parts, error) {
	p := &Parts{Exports: map[string]bool{}, Imports: map[string]bool{}, Runtime: im.runtime()}
	if e, err := elf.Open(im.Path); err == nil {
		defer e.Close()
		return p, p.readELF(e)
	}
	if im.windows != nil {
		l, err := load(im.Path)
		if err != nil {
			return nil, err
		}
		defer l.Close()
		p.readPE(l)
		return p, nil
	}
	m, err := mac.Open(im.Path)
	if err != nil {
		return nil, err
	}
	defer m.Close()
	return p, p.readMachO(m)
}

// runtime finds the code of crtbegin.o. Linkers can list functions of a file
// without a name after it, so only its own ones count.
func (im *Image) runtime() (out [][2]uint64) {
	for _, u := range im.units {
		switch u.path {
		case "crtstuff.c": // gcc's functions have no size. frame_dummy, the last one, only calls another
			const most = 512
			from, to := u.syms["deregister_tm_clones"].Addr, u.syms["frame_dummy"].Addr
			if from != 0 && to > from && to-from < most {
				out = append(out, [2]uint64{from, to})
			}
		case "crtbegin.c": // LLVM's
			for _, n := range []string{"__do_init", "__do_fini"} {
				if s := u.syms[n]; s.Size > 0 {
					out = append(out, [2]uint64{s.Addr, s.Addr + s.Size})
				}
			}
		}
	}
	return out
}

// Names returns the names of the program's functions and variables by
// address.
func (im *Image) Names() map[uint64]string {
	out := map[uint64]string{}
	for _, u := range im.units {
		for n, y := range u.syms {
			if !y.TLS {
				out[y.Addr] = n
			}
		}
	}
	for n, y := range im.Globals {
		if !y.TLS {
			out[y.Addr] = n
		}
	}
	return out
}

func (p *Parts) readELF(e *elf.File) error {
	for _, s := range e.Progs {
		part := Part{Addr: s.Vaddr, Size: s.Memsz}
		switch s.Type {
		case elf.PT_LOAD:
			prot := 0
			for f, bit := range map[elf.ProgFlag]int{elf.PF_R: Read, elf.PF_W: Write, elf.PF_X: Exec} {
				if s.Flags&f != 0 {
					prot |= bit
				}
			}
			p.segments = append(p.segments, segment{part, prot})
		case elf.PT_GNU_RELRO:
			p.relro = part
		}
	}
	for _, s := range e.Sections {
		part := Part{Name: s.Name, Addr: s.Addr, Size: s.Size}
		switch {
		case s.Flags&elf.SHF_ALLOC == 0 || s.Flags&elf.SHF_TLS != 0:
		case s.Type == elf.SHT_INIT_ARRAY:
			p.Startup = append(p.Startup, part)
		case s.Type == elf.SHT_PROGBITS && s.Flags&elf.SHF_EXECINSTR != 0:
			var err error
			if part.Bytes, err = s.Data(); err != nil {
				return err
			}
			p.Code = append(p.Code, part)
		case s.Type == elf.SHT_PROGBITS && s.Flags&elf.SHF_WRITE != 0:
			p.Data = append(p.Data, part)
		}
	}
	dyn, err := e.DynamicSymbols()
	if err != nil {
		return nil // it has no libraries
	}
	for _, s := range dyn {
		if s.Section == elf.SHN_UNDEF {
			p.Imports[s.Name] = true
		} else {
			p.Exports[s.Name] = true
		}
	}
	syms, err := e.Symbols()
	for _, s := range syms {
		if n, _, _ := strings.Cut(s.Name, "@"); s.Section == elf.SHN_UNDEF {
			p.Imports[n] = true
		}
	}
	return err
}

func (p *Parts) readMachO(m *macho.File) error {
	for _, l := range m.Loads {
		if s, ok := l.(*macho.Segment); ok && s.Name != "__PAGEZERO" {
			prot := int(s.Prot)
			if s.Name == "__DATA_CONST" {
				prot = Read
			}
			p.segments = append(p.segments, segment{Part{Name: s.Name, Addr: s.Addr, Size: s.Memsz}, prot})
		}
	}
	const typeMask, zeroFill, gbZeroFill, modInit, initOffsets, pureCode = 0xff, 0x1, 0xc, 0x9, 0x16, 0x80000000
	for _, s := range m.Sections {
		part := Part{Name: s.Name, Addr: s.Addr, Size: s.Size}
		switch t := s.Flags & typeMask; {
		case t == modInit || t == initOffsets:
			p.Startup, p.Offsets = append(p.Startup, part), t == initOffsets
		case s.Flags&pureCode != 0 && s.Name == "__text":
			var err error
			if part.Bytes, err = s.Data(); err != nil {
				return err
			}
			p.Code = append(p.Code, part)
		case strings.HasPrefix(s.Seg, "__DATA") && t != zeroFill && t != gbZeroFill && !strings.HasPrefix(s.Name, "__thread"):
			p.Data = append(p.Data, part)
		}
	}
	if m.Symtab == nil {
		return nil
	}
	for _, s := range m.Symtab.Syms {
		if s.Type&0xe0 != 0 || s.Type&1 == 0 || s.Type&0x10 != 0 {
			continue
		}
		if s.Type&0x0e == 0 {
			p.Imports[s.Name] = true
		} else {
			p.Exports[s.Name] = true
		}
	}
	return nil
}
