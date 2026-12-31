// Package debug makes the object files that tell gdb and lldb about patched code.
package debug

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

var le = binary.LittleEndian

var useful = map[string]bool{
	".debug_info": true, ".debug_types": true, ".debug_abbrev": true, ".debug_line": true, ".debug_line_str": true,
	".debug_str": true, ".debug_str_offsets": true, ".debug_addr": true, ".debug_ranges": true, ".debug_rnglists": true,
	".debug_loc": true, ".debug_loclists": true, ".debug_macro": true, ".debug_macinfo": true, ".debug_frame": true,
}

// steps are 8 bytes each that calls pass through on their way to the new code.
func Object(p *link.Patch, f *link.Loaded, steps []uint64) ([]byte, error) {
	w := newWriter()
	for _, a := range f.Pieces {
		name, flags := ".data", elf.SHF_ALLOC|elf.SHF_WRITE
		switch a.Kind {
		case obj.Text:
			name, flags = ".text", elf.SHF_ALLOC|elf.SHF_EXECINSTR
		case obj.ROData:
			name, flags = ".rodata", elf.SHF_ALLOC
		}
		sec := w.section(name, elf.SHT_PROGBITS, flags, a.Addr, a.Data)
		for _, n := range a.Names {
			s := symbol(n)
			if f.File.MachO {
				s = strings.TrimPrefix(s, "_")
			}
			w.symbol(s, sec, a.Addr, a.Size, a.Kind == obj.Text, n.Global)
		}
	}
	for _, at := range steps {
		// gdb steps through a section of this name without stopping
		w.section(".plt", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_EXECINSTR, at, make([]byte, 8))
	}
	// Without a symbol, lldb gets the caller of a stub wrong. It finds the
	// section of a symbol by its name.
	for i, at := range f.Stubs {
		sec := w.section(fmt.Sprintf(".stub%d", i), elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_EXECINSTR, at, p.Code[at-p.CodeAddr:][:8])
		w.symbol("stub", sec, at, 8, true, false)
	}
	if p.Unwind != 0 {
		at := p.Unwind - p.DataAddr
		w.section(".eh_frame", elf.SHT_PROGBITS, elf.SHF_ALLOC, p.Unwind, p.Data[at:at+p.UnwindLen])
	}
	if f.File.Sections != nil {
		secs, err := sections(f)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		for _, s := range secs {
			w.section(s.name, elf.SHT_PROGBITS, 0, 0, s.data)
		}
	}
	return w.bytes(), nil
}

type section struct {
	name string
	data []byte
}

func sections(f *link.Loaded) ([]section, error) {
	raw, err := f.File.Sections()
	if err != nil {
		return nil, err
	}
	var out []*section
	at := map[string]*section{}
	base := make([]int, len(raw))
	for i, s := range raw {
		if !useful[s.Name] || f.File.MachO && s.Name == ".debug_loc" {
			continue
		}
		t := at[s.Name]
		if t == nil {
			t = &section{name: s.Name}
			at[s.Name] = t
			out = append(out, t)
		}
		base[i] = len(t.data)
		t.data = append(t.data, s.Data...)
	}
	var starts []start
	addrs := map[int]*obj.Sym{}
	for i, s := range raw {
		t := at[s.Name]
		if t == nil {
			continue
		}
		for _, r := range s.Relocs {
			b := t.data[base[i]+int(r.Off):]
			var v uint64
			switch {
			case r.Sym == nil:
				v = uint64(base[r.Section]) + uint64(r.Add)
			case r.TLS:
				threadLocal(t.data, base[i]+int(r.Off))
				continue
			default:
				var ok bool
				v, ok = f.Address(r.Sym)
				if v += uint64(r.Add); !ok {
					// as linkers do for dropped functions: two zeros would end a list of ranges
					v = 0
					if s.Name == ".debug_ranges" || s.Name == ".debug_loc" {
						v = 1
					}
					if s.Name == ".debug_rnglists" {
						empty(t.data, base[i]+int(r.Off))
					}
				}
				if s.Name == ".debug_addr" {
					addrs[base[i]+int(r.Off)] = r.Sym.Next(uint64(r.Add))
				}
				if s.Name == ".debug_line" && r.Size == 8 {
					starts = append(starts, start{base[i] + int(r.Off), r.Sym.Next(uint64(r.Add))})
				}
			}
			if r.Size == 8 {
				le.PutUint64(b, v)
			} else if v == uint64(uint32(v)) {
				le.PutUint32(b, uint32(v))
			} else {
				return nil, fmt.Errorf("%s: an address doesn't fit", s.Name)
			}
		}
	}
	get := func(name string) []byte {
		if s := at[name]; s != nil {
			return s.data
		}
		return nil
	}
	if s := at[".debug_line"]; s != nil {
		if b, err := lines(f, get, starts); err == nil {
			s.data = b
		} else if f.File.MachO {
			return nil, err
		}
	}
	if f.File.MachO {
		for _, n := range []string{".debug_loclists", ".debug_rnglists"} {
			if s := at[n]; s == nil {
				continue
			} else if b, ok := lists(f, get, addrs, n); ok {
				s.data = b
			} else if n == ".debug_loclists" {
				out = slices.DeleteFunc(out, func(o *section) bool { return o == s })
			}
		}
	}
	d, err := dwarf.New(get(".debug_abbrev"), nil, nil, get(".debug_info"), get(".debug_line"), nil, get(".debug_ranges"), get(".debug_str"))
	for _, s := range out {
		if err == nil {
			err = d.AddSection(s.name, s.data)
		}
	}
	if f.Correct != nil {
		if err == nil {
			err = f.Correct(d)
		}
		if err != nil {
			return nil, nil // the variables would be in the wrong places
		}
	}
	if s := at[".debug_abbrev"]; s != nil && (f.File.MachO || err != nil || !bounded(f, d)) {
		unbound(s.data, f.File.MachO)
	}
	if i, a := at[".debug_info"], at[".debug_abbrev"]; i != nil && a != nil && err == nil && !f.File.MachO {
		i.data, a.data = inner(f, d, i.data, a.data)
	}
	res := make([]section, len(out))
	for i, s := range out {
		res[i] = *s
	}
	return res, nil
}

// At address 0, gdb takes a variable for one that the linker dropped, and shows the program's own.
func threadLocal(b []byte, at int) {
	if at >= 2 && at+8 < len(b) && b[at-2] == 10 && b[at-1] == 0x0e && (b[at+8] == 0xe0 || b[at+8] == 0x9b) {
		copy(b[at-2:], []byte{0x89, 0, 3, 0, 0, 0, 0, 0, 0, 0, 0})
	}
}

// empty makes a range of a dropped function empty. at is where its start is.
func empty(b []byte, at int) {
	if at < 1 || b[at-1] != 7 { // DW_RLE_start_length
		return
	}
	for i := at + 8; i < len(b); i++ {
		last := b[i] < 0x80
		if b[i] &= 0x80; last {
			return
		}
	}
}

// bounded tells whether the ranges of the whole file cover only what was loaded.
func bounded(f *link.Loaded, d *dwarf.Data) bool {
	cu, err := d.Reader().Next()
	if err != nil || cu == nil {
		return false
	}
	ranges, err := d.Ranges(cu)
	return err == nil && !slices.ContainsFunc(ranges, func(r [2]uint64) bool { return r[0] != r[1] && !loads(f, r[0], r[1]) })
}

func loads(f *link.Loaded, from, to uint64) bool {
	return slices.ContainsFunc(f.Pieces, func(a link.Piece) bool {
		return a.Kind == obj.Text && a.Addr <= from && from < to && to <= a.Addr+a.Size
	})
}

// unbound hides the address range of the whole file.
func unbound(b []byte, bounds bool) {
	abbrevs(b, func(tag, attr uint64, at int) {
		switch {
		case tag != 0x11: // DW_TAG_compile_unit
		case attr == 0x55: // DW_AT_ranges
			b[at] = 6
		case bounds && (attr == 0x11 || attr == 0x12): // DW_AT_low_pc, DW_AT_high_pc
			b[at] = byte(attr) - 0x11 + 4
		}
	})
}

// abbrevs calls f for each attribute of a table, and returns its last code and where it ends.
func abbrevs(b []byte, f func(tag, attr uint64, at int)) (last uint64, end int) {
	r := &reader{b: b}
	for {
		code := r.uleb()
		if r.bad {
			return 0, 0
		} else if code == 0 {
			return last, r.at
		}
		last = max(last, code)
		tag := r.uleb()
		r.skip(1)
		for {
			at := r.at
			attr, form := r.uleb(), r.uleb()
			if form == 0x21 { // DW_FORM_implicit_const
				r.uleb()
			}
			if attr == 0 && form == 0 || r.bad {
				break
			}
			f(tag, attr, at)
		}
	}
}

type reader struct {
	b   []byte
	at  int
	bad bool
}

func (r *reader) skip(n int) []byte {
	if r.at+n > len(r.b) {
		r.bad = true
		return make([]byte, n)
	}
	r.at += n
	return r.b[r.at-n : r.at]
}

func (r *reader) uleb() (v uint64) {
	for s := 0; !r.bad; s += 7 {
		c := r.skip(1)[0]
		v |= uint64(c&0x7f) << s
		if c < 0x80 {
			break
		}
	}
	return v
}

// writer makes an ELF file, also on macOS: lldb reads those everywhere.
type writer struct {
	body    []byte
	heads   []elf.Section64
	names   []byte
	syms    [2][]elf.Sym64 // local, global
	strings []byte
}

const headSize = 64

func newWriter() *writer {
	return &writer{body: make([]byte, headSize), heads: make([]elf.Section64, 1), names: []byte{0}, strings: []byte{0}, syms: [2][]elf.Sym64{{{}}, nil}}
}

func (w *writer) section(name string, typ elf.SectionType, flags elf.SectionFlag, addr uint64, data []byte) int {
	for len(w.body)%16 != 0 {
		w.body = append(w.body, 0)
	}
	h := elf.Section64{Name: uint32(len(w.names)), Type: uint32(typ), Flags: uint64(flags), Addr: addr, Off: uint64(len(w.body)), Size: uint64(len(data)), Addralign: 1}
	w.names = append(append(w.names, name...), 0)
	w.body = append(w.body, data...)
	w.heads = append(w.heads, h)
	return len(w.heads) - 1
}

func (w *writer) symbol(name string, sec int, addr, size uint64, fn, global bool) {
	bind, typ, i := elf.STB_LOCAL, elf.STT_OBJECT, 0
	if global {
		bind, i = elf.STB_GLOBAL, 1
	}
	if fn {
		typ = elf.STT_FUNC
	}
	w.syms[i] = append(w.syms[i], elf.Sym64{Name: uint32(len(w.strings)), Info: elf.ST_INFO(bind, typ), Shndx: uint16(sec), Value: addr, Size: size})
	w.strings = append(append(w.strings, name...), 0)
}

func (w *writer) bytes() []byte {
	var b bytes.Buffer
	binary.Write(&b, le, append(w.syms[0], w.syms[1]...))
	n := w.section(".symtab", elf.SHT_SYMTAB, 0, 0, b.Bytes())
	w.heads[n].Link, w.heads[n].Info = uint32(n)+1, uint32(len(w.syms[0]))
	w.heads[n].Entsize, w.heads[n].Addralign = elf.Sym64Size, 8
	w.section(".strtab", elf.SHT_STRTAB, 0, 0, w.strings)
	n = w.section(".shstrtab", elf.SHT_STRTAB, 0, 0, nil)
	w.heads[n].Size = uint64(len(w.names))
	w.body = append(w.body, w.names...)
	for len(w.body)%16 != 0 {
		w.body = append(w.body, 0)
	}
	h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(machine()), Version: 1, Shoff: uint64(len(w.body)), Ehsize: headSize, Shentsize: 64, Shnum: uint16(len(w.heads)), Shstrndx: uint16(n)}
	copy(h.Ident[:], elf.ELFMAG)
	h.Ident[elf.EI_CLASS], h.Ident[elf.EI_DATA], h.Ident[elf.EI_VERSION] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB), 1
	b.Reset()
	binary.Write(&b, le, h)
	copy(w.body, b.Bytes())
	b.Reset()
	binary.Write(&b, le, w.heads)
	return append(w.body, b.Bytes()...)
}

func machine() elf.Machine {
	if runtime.GOARCH == "arm64" {
		return elf.EM_AARCH64
	}
	return elf.EM_X86_64
}
