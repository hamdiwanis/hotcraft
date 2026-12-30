package obj

import (
	"bytes"
	"cmp"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/shared"
)

var le = binary.LittleEndian

// large matches the sections of -mcmodel=medium and large that may be far away.
var large = regexp.MustCompile(`^\.l(text|rodata|data|bss)\b`)

// Makers returns what compilers have written about themselves.
func Makers(e *elf.File) []string {
	s := e.Section(".comment")
	if s == nil {
		return nil
	}
	b, _ := s.Data()
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == 0 })
}

// readELF makes one atom of each section: hotcraft compiles with
// -ffunction-sections -fdata-sections, so each holds one function or variable.
func (f *File) readELF(b []byte) error {
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return err
	}
	if e.Machine != elf.EM_X86_64 && e.Machine != elf.EM_AARCH64 {
		return fmt.Errorf("unsupported CPU %v", e.Machine)
	}
	f.arm64, f.Makers = e.Machine == elf.EM_AARCH64, Makers(e)
	syms, err := Symbols(e)
	if err != nil {
		return err
	}
	for i := range syms {
		syms[i].Name = shared.String(mangle.Plain(syms[i].Name))
	}
	atoms := make([]*Atom, len(e.Sections))
	for i, s := range e.Sections {
		s.Name = shared.String(large.ReplaceAllString(mangle.Plain(s.Name), ".$1"))
		if s.Name == ".note.GNU-stack" {
			f.ExecStack = s.Flags&elf.SHF_EXECINSTR != 0
		}
		if s.Flags&elf.SHF_ALLOC == 0 || s.Name == ".eh_frame" || s.Type == elf.SHT_NOTE {
			continue
		}
		a := &Atom{Section: s.Name, Align: max(s.Addralign, 1), Size: s.Size, Addr: addressOf(i)}
		if s.Flags&elf.SHF_MERGE != 0 {
			a.EntSize, a.Strings = s.Entsize, s.Flags&elf.SHF_STRINGS != 0
		}
		switch {
		case s.Flags&elf.SHF_TLS != 0:
			a.Kind = TLS
		case s.Type == elf.SHT_NOBITS:
			a.Kind = BSS
		case s.Type == elf.SHT_INIT_ARRAY || s.Type == elf.SHT_PREINIT_ARRAY || strings.HasPrefix(s.Name, ".ctors") || s.Type == elf.SHT_FINI_ARRAY:
			a.Kind = Init
		case s.Flags&elf.SHF_EXECINSTR != 0:
			a.Kind = Text
		case s.Flags&elf.SHF_WRITE != 0 && !strings.HasPrefix(s.Name, ".data.rel.ro"):
			a.Kind = Data
		default:
			a.Kind = ROData
		}
		if s.Type != elf.SHT_NOBITS {
			if a.Data, err = s.Data(); err != nil {
				return err
			}
		}
		atoms[i] = a
		f.Atoms = append(f.Atoms, a)
	}
	for _, s := range e.Sections {
		if s.Type != elf.SHT_GROUP || s.Info == 0 || int(s.Info) > len(syms) {
			continue
		}
		d, err := s.Data()
		if err != nil {
			return err
		}
		if len(d) < 4 || le.Uint32(d)&1 == 0 { // GRP_COMDAT
			continue
		}
		for d = d[4:]; len(d) >= 4; d = d[4:] {
			if i := le.Uint32(d); int(i) < len(atoms) && atoms[i] != nil {
				atoms[i].Group = syms[s.Info-1].Name
			}
		}
	}
	// Symbols() leaves out the null symbol, so symbol n is refs[n].
	refs := make([]*Sym, len(syms)+1)
	refs[0] = &Sym{}
	for i, s := range syms {
		bind := elf.ST_BIND(s.Info) // STB_LOOS is STB_GNU_UNIQUE
		n := &Sym{Name: s.Name, Off: s.Value, Size: s.Size, Global: bind != elf.STB_LOCAL, Weak: bind == elf.STB_WEAK || bind == elf.STB_LOOS, Unique: bind == elf.STB_LOOS}
		n.Picks = elf.ST_TYPE(s.Info) == elf.STT_GNU_IFUNC && s.Section != elf.SHN_UNDEF
		vis := elf.ST_VISIBILITY(s.Other)
		n.Hidden, n.Shut = vis == elf.STV_HIDDEN || vis == elf.STV_INTERNAL, vis == elf.STV_PROTECTED
		refs[i+1] = n
		if s.Section == Common {
			// A C tentative definition: Value is its alignment.
			a := &Atom{Section: Tentative, Kind: BSS, Align: max(s.Value, 1), Size: s.Size, Names: []*Sym{n}}
			n.Atom, n.Off = a, 0
			f.Atoms = append(f.Atoms, a)
			f.Defs[s.Name] = n
			continue
		}
		if s.Section == elf.SHN_UNDEF || int(s.Section) >= len(atoms) {
			continue
		}
		n.Atom = atoms[s.Section]
		if n.Atom == nil {
			continue
		}
		switch elf.ST_TYPE(s.Info) {
		case elf.STT_SECTION, elf.STT_FILE:
			n.Name, n.Start = "", true
			continue
		}
		if s.Name == "" || strings.HasPrefix(s.Name, ".L") || strings.HasPrefix(s.Name, "GCC_except_table") || literal.MatchString(s.Name) || Mapping(e.Machine, s.Name) {
			n.Name = ""
			continue
		}
		f.Defs[s.Name] = n
	}
	f.Sections = func() ([]DebugSection, error) {
		e, err := elf.Open(f.Path)
		if err != nil {
			return nil, err
		}
		defer e.Close()
		return debugELF(e, syms, refs)
	}
	if err := name(refs); err != nil {
		return err
	}
	for _, s := range e.Sections {
		if s.Type != elf.SHT_RELA || int(s.Info) >= len(atoms) {
			continue
		}
		switch e.Sections[s.Info].Name {
		case ".debug_info":
			if f.places.info, err = allRelocs(s, refs); err != nil {
				return err
			}
			continue
		case ".debug_addr":
			if f.places.addr, err = allRelocs(s, refs); err != nil {
				return err
			}
			continue
		}
		eh := e.Sections[s.Info].Name == ".eh_frame"
		if atoms[s.Info] == nil && !eh {
			continue
		}
		d, err := s.Data()
		if err != nil {
			return err
		}
		var rs []Reloc
		for ; len(d) >= 24; d = d[24:] {
			info := le.Uint64(d[8:])
			r := Reloc{Off: le.Uint64(d), Add: int64(le.Uint64(d[16:]))}
			i := info >> 32
			if i >= uint64(len(refs)) || r.Off >= e.Sections[s.Info].Size {
				return fmt.Errorf("%s refers to something that isn't there", s.Name)
			}
			r.Sym = refs[i]
			if e.Machine == elf.EM_AARCH64 {
				t := elf.R_AARCH64(uint32(info))
				if t == elf.R_AARCH64_NONE {
					continue
				}
				k, ok := aarch64[t]
				if !ok {
					k, r.Type = Unknown, uint32(t)
				}
				r.Kind, r.ThreadLocal = k, k == TPPage21 || k == TPPageOff12
				rs = append(rs, r)
				continue
			}
			t := elf.R_X86_64(uint32(info))
			switch t {
			case elf.R_X86_64_NONE:
				continue
			case elf.R_X86_64_64:
				r.Kind = Abs64
			case elf.R_X86_64_PC32, elf.R_X86_64_GOTPC32:
				r.Kind = PCRel32
			case elf.R_X86_64_PC64, elf.R_X86_64_GOTPC64:
				r.Kind = PCRel64
			case elf.R_X86_64_GOTOFF64, elf.R_X86_64_PLTOFF64:
				r.Kind = GOTOff64
			case elf.R_X86_64_GOT64:
				r.Kind = GOTSlot64
			case elf.R_X86_64_PLT32:
				r.Kind = Call32
			case elf.R_X86_64_GOTPCREL, elf.R_X86_64_GOTPCRELX, elf.R_X86_64_REX_GOTPCRELX:
				r.Kind = GOTPCRel32
			case elf.R_X86_64_GOTTPOFF:
				r.Kind, r.ThreadLocal = TPOffGOT32, true
			case elf.R_X86_64_32:
				r.Kind = Abs32
			case elf.R_X86_64_32S:
				r.Kind = Abs32S
			case elf.R_X86_64_TPOFF32:
				r.Kind, r.ThreadLocal = TPOff32, true
			case elf.R_X86_64_TLSGD:
				r.Kind, r.ThreadLocal = TLSPair32, true
			case elf.R_X86_64_TLSLD:
				r.Kind, r.ThreadLocal = TLSModule32, true
			case elf.R_X86_64_DTPOFF32:
				r.Kind, r.ThreadLocal = TLSOff32, true
			default:
				r.Kind, r.Type = Unknown, uint32(t)
			}
			rs = append(rs, r)
		}
		if eh {
			ehd, err := e.Sections[s.Info].Data()
			if err != nil {
				return err
			}
			if err := f.readEHFrame(ehd, rs); err != nil {
				return err
			}
			continue
		}
		a := atoms[s.Info]
		for i := range rs {
			r := &rs[i]
			r.Off -= uint64(len(a.Lead))
			// For a static function gas writes a call like any other reference.
			if a.Kind == Text && r.Kind == PCRel32 && r.Off > 0 && r.Off <= uint64(len(a.Data)) && (a.Data[r.Off-1] == 0xe8 || a.Data[r.Off-1] == 0xe9) {
				r.Kind = Call32
			}
		}
		a.Relocs = append(a.Relocs, rs...)
	}
	for _, a := range f.Atoms {
		slices.SortStableFunc(a.Relocs, func(a, b Reloc) int { return cmp.Compare(a.Off, b.Off) })
		if a.Kind == Text {
			a.tails()
		}
	}
	for _, a := range atoms {
		if a != nil && a.Section == ".text.startup" {
			f.splitStartup(a)
		}
	}
	return nil
}

func name(refs []*Sym) error {
	first := map[*Atom]uint64{}
	for _, n := range refs {
		if a := n.Atom; a != nil && a.Kind == Text && n.Name != "" {
			if off, ok := first[a]; !ok || n.Off < off {
				first[a] = n.Off
			}
		}
	}
	for a, off := range first {
		if off > uint64(len(a.Data)) {
			return fmt.Errorf("no symbol is inside the section %s", a.Section)
		}
		a.Lead, a.Data, a.Size, a.Addr = a.Data[:off], a.Data[off:], a.Size-off, a.Addr+off
	}
	for _, n := range refs {
		if n.Atom == nil {
			continue
		}
		if n.Off -= first[n.Atom]; n.Off == 0 && n.Name != "" {
			n.Atom.Names = append(n.Atom.Names, n)
		}
	}
	return nil
}

// readEHFrame splits an .eh_frame section into its records.
func (f *File) readEHFrame(b []byte, rs []Reloc) error {
	cies := map[uint64]*Record{}
	rs = slices.Clone(rs)
	slices.SortStableFunc(rs, func(a, b Reloc) int { return cmp.Compare(a.Off, b.Off) })
	for at := uint64(0); at+8 <= uint64(len(b)); {
		n := uint64(le.Uint32(b[at:]))
		if n == 0 {
			break
		}
		if n == 0xffffffff || at+4+n > uint64(len(b)) {
			return fmt.Errorf("unsupported .eh_frame record at %#x", at)
		}
		end := at + 4 + n
		rec := &Record{Data: bytes.Clone(b[at:end])}
		for ; len(rs) > 0 && rs[0].Off < end; rs = rs[1:] {
			r := rs[0]
			r.Off -= at
			rec.Relocs = append(rec.Relocs, r)
		}
		if id := uint64(le.Uint32(b[at+4:])); id == 0 {
			cies[at] = rec
		} else {
			cie := cies[at+4-id]
			var fn *Atom
			for _, r := range rec.Relocs {
				if r.Off == 8 {
					fn = r.Sym.Atom
				}
			}
			if cie == nil || len(rec.Data) < 16 {
				return fmt.Errorf("no CIE for the .eh_frame record at %#x, or it is too short", at)
			}
			if fn != nil {
				f.Frames[fn] = append(f.Frames[fn], &Frame{Func: fn, CIE: cie, FDE: rec})
			}
		}
		at = end
	}
	return nil
}
