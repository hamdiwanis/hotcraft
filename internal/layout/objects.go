package layout

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/codeview"
	"github.com/hamdiwanis/hotcraft/internal/coff"
	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/mangle"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

var le = binary.LittleEndian

// objects finds the variables that are objects of a named type.
type objects struct {
	symbols
	seen  []object
	carry []dwarf.Offset // variables that a HOTCRAFT_CARRIES makes
}

type object struct {
	at     dwarf.Offset
	symbol string
}

// see notes a variable. It reports false for one that isn't the program's.
func (o *objects) see(e *dwarf.Entry, name string, loc []byte) bool {
	if n := name[strings.LastIndex(name, ":")+1:]; strings.HasPrefix(n, "hotcraft_carries_") {
		o.carry = append(o.carry, e.Offset)
		return false
	}
	symbol := o.symbols.find(loc)
	if symbol == "" {
		symbol = "?" + name
	}
	o.seen = append(o.seen, object{e.Offset, symbol})
	return !strings.HasSuffix(name, "::") && name != ""
}

func (o *objects) add(d *data, out Types) error {
	for _, v := range o.seen {
		t, err := typeOf(d, v.at, false)
		if err != nil {
			return err
		}
		if t != "" {
			for out["object "+v.symbol] != "" && out["object "+v.symbol] != t {
				v.symbol += "#" // it can't be told from another one
			}
			out["object "+v.symbol] = t
		}
	}
	for _, v := range o.carry {
		t, err := typeOf(d, v, true)
		if err != nil {
			return err
		}
		if t != "" {
			out["carries "+t] = ""
		}
	}
	return nil
}

// typeOf returns the name of the type that an entry is an object of, or
// points to.
func typeOf(d *data, at dwarf.Offset, pointer bool) (string, error) {
	r := d.Reader()
	for range 64 {
		if n := d.named[at]; n != "" {
			return n, nil
		}
		r.Seek(at)
		e, err := r.Next()
		if err != nil || e == nil {
			return "", err
		}
		next, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		switch e.Tag {
		case dwarf.TagPointerType:
			ok = ok && pointer
			pointer = false
		case dwarf.TagVariable:
			if origin, is := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset); is && !ok {
				next, ok = origin, true
			}
			if decl, is := e.Val(dwarf.AttrSpecification).(dwarf.Offset); is && !ok {
				next, ok = decl, true
			}
		case dwarf.TagMember, dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagArrayType:
		default:
			ok = false
		}
		if !ok {
			return "", nil
		}
		at = next
	}
	return "", nil
}

// symbols finds the symbol at an address that the debug information gives.
type symbols struct {
	names map[uint64]string
	table []byte // addresses that it refers to by number

	threadLocals []string // in an ELF file

	constant map[uint64]bool
}

func (s symbols) threadLocal(name string) bool {
	return name != "" && slices.ContainsFunc(s.threadLocals, func(s string) bool {
		s, _, _ = strings.Cut(s, ".") // gcc numbers those in functions
		return s == name || strings.HasPrefix(s, "_Z") && strings.Contains(s, fmt.Sprint(len(name), name))
	})
}

func (s symbols) find(loc []byte) string {
	if at, ok := s.address(loc); ok {
		return s.names[at]
	}
	return ""
}

func (s symbols) address(loc []byte) (at uint64, ok bool) {
	const addr, addrx = 0x03, 0xa1
	switch {
	case len(loc) == 9 && loc[0] == addr:
		return le.Uint64(loc[1:]), true
	case len(loc) > 0 && loc[0] == addrx:
		if n, size := binary.Uvarint(loc[1:]); size == len(loc)-1 && 8*n+16 <= uint64(len(s.table)) {
			return le.Uint64(s.table[8+8*n:]), true // after its header
		}
	}
	return 0, false
}

// open returns nil without debug information: compilers write none for an empty source.
func open(path string) (*dwarf.Data, symbols, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, symbols{}, err
	}
	if bytes.HasPrefix(b, []byte("\x7fELF")) {
		return openELF(b)
	}
	if coff.Is(b) {
		return openCOFF(b)
	}
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, symbols{}, err
	}
	if m.Section("__debug_info") == nil && m.Section("__zdebug_info") == nil {
		return nil, symbols{}, nil
	}
	s := symbols{names: map[uint64]string{}, constant: map[uint64]bool{}}
	if m.Symtab != nil {
		for _, y := range m.Symtab.Syms {
			const stab, kind, inSection = 0xe0, 0x0e, 0x0e
			if y.Type&stab == 0 && y.Type&kind == inSection && !strings.HasPrefix(y.Name, "ltmp") {
				s.names[y.Value] = y.Name
				if i := int(y.Sect) - 1; i < len(m.Sections) && (m.Sections[i].Seg == "__TEXT" || m.Sections[i].Name == "__const") {
					s.constant[y.Value] = true
				}
			}
		}
	}
	if t := m.Section("__debug_addr"); t != nil {
		if s.table, err = t.Data(); err != nil {
			return nil, s, err
		}
	}
	d, err := m.DWARF()
	return d, s, err
}

func openCOFF(b []byte) (*dwarf.Data, symbols, error) {
	s := symbols{names: map[uint64]string{}, constant: map[uint64]bool{}}
	o, err := coff.Read(b)
	if err != nil {
		return nil, s, err
	}
	i, err := codeview.Object(o)
	if err != nil {
		return nil, s, err
	}
	for at, names := range i.Names {
		s.names[at] = names[0]
		s.constant[at] = o.Sections[at>>32-1].Flags&coff.Write == 0
	}
	return i.Data, s, nil
}

// openELF moves the sections of an object file apart, by changing the values
// of its symbols: all begin at address 0, and each holds one variable.
func openELF(b []byte) (*dwarf.Data, symbols, error) {
	s := symbols{names: map[uint64]string{}, constant: map[uint64]bool{}}
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, s, err
	}
	if e.Section(".debug_info") == nil && e.Section(".zdebug_info") == nil {
		return nil, s, nil
	}
	b, _, err = obj.Spread(b, func(i int, s *elf.Section) uint64 {
		if s.Flags&elf.SHF_ALLOC == 0 {
			return 0
		}
		return uint64(i) << 32
	})
	if err != nil {
		return nil, s, err
	}
	if e, err = elf.NewFile(bytes.NewReader(b)); err != nil {
		return nil, s, err
	}
	list, err := e.Symbols()
	if err != nil {
		return nil, s, err
	}
	for _, y := range list {
		y.Name = mangle.Plain(y.Name)
		switch elf.ST_TYPE(y.Info) {
		case elf.STT_OBJECT, elf.STT_FUNC:
			s.names[y.Value] = y.Name
			if i := int(y.Section); i < len(e.Sections) && (e.Sections[i].Flags&elf.SHF_WRITE == 0 || strings.HasPrefix(e.Sections[i].Name, ".data.rel.ro")) {
				s.constant[y.Value] = true
			}
		case elf.STT_TLS:
			s.threadLocals = append(s.threadLocals, y.Name)
		}
	}
	if t := e.Section(".debug_addr"); t != nil {
		if s.table, err = t.Data(); err != nil {
			return nil, s, err
		}
		if r := e.Section(".rela.debug_addr"); r != nil {
			rela, err := r.Data()
			if err != nil {
				return nil, s, err
			}
			for ; len(rela) >= 24; rela = rela[24:] {
				at, sym := le.Uint64(rela), le.Uint64(rela[8:])>>32
				if sym > 0 && sym <= uint64(len(list)) && at+8 <= uint64(len(s.table)) {
					le.PutUint64(s.table[at:], list[sym-1].Value+le.Uint64(rela[16:]))
				}
			}
		}
	}
	d, err := e.DWARF()
	return d, s, err
}
