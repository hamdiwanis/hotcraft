// Package codeview reads the debug information that compilers write on Windows,
// and gives it as DWARF, which is what hcc's checks know.
package codeview

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var le = binary.LittleEndian

// Kinds of types, as Microsoft's cvinfo.h and LLVM's CodeViewTypes.def have them.
const (
	lfVTShape     = 0x000a
	lfEndPrecomp  = 0x0014
	lfModifier    = 0x1001
	lfPointer     = 0x1002
	lfProcedure   = 0x1008
	lfMFunction   = 0x1009
	lfArgList     = 0x1201
	lfFieldList   = 0x1203
	lfBitField    = 0x1205
	lfMethodList  = 0x1206
	lfBClass      = 0x1400
	lfVBClass     = 0x1401
	lfIVBClass    = 0x1402
	lfIndex       = 0x1404
	lfVFuncTab    = 0x1409
	lfEnumerate   = 0x1502
	lfArray       = 0x1503
	lfClass       = 0x1504
	lfStructure   = 0x1505
	lfUnion       = 0x1506
	lfEnum        = 0x1507
	lfPrecomp     = 0x1509
	lfMember      = 0x150d
	lfStMember    = 0x150e
	lfMethod      = 0x150f
	lfNestType    = 0x1510
	lfOneMethod   = 0x1511
	lfTypeServer2 = 0x1515
	lfInterface   = 0x1519
	lfFuncID      = 0x1601
	lfMFuncID     = 0x1602
	lfBuildInfo   = 0x1603
	lfStringID    = 0x1605
	lfUDTSrcLine  = 0x1606
	lfUDTModLine  = 0x1607
)

// Kinds of symbols.
const (
	sEnd          = 0x0006
	sBlock32      = 0x1103
	sConstant     = 0x1107
	sUDT          = 0x1108
	sLData32      = 0x110c
	sGData32      = 0x110d
	sLProc32      = 0x110f
	sGProc32      = 0x1110
	sLThread32    = 0x1112
	sGThread32    = 0x1113
	sCompile3     = 0x113c
	sLProc32ID    = 0x1146
	sGProc32ID    = 0x1147
	sBuildInfo    = 0x114c
	sInlineSite   = 0x114d
	sInlineEnd    = 0x114e
	sProcIDEnd    = 0x114f
	sLProc32DPC   = 0x1155
	sLProc32DPCID = 0x1156
	sInlineSite2  = 0x115d
	sThunk32      = 0x1102
	sWith32       = 0x1104
	sSepCode      = 0x1132
)

var errCut = errors.New("the debug information is cut off")

// record is one with its kind, and what it has after that.
type record struct {
	kind uint16
	data []byte
	at   int // where data begins
}

// records splits what has one after the other. align is 4 for types and symbols of a PDB.
func records(b []byte, each func(r record) error) error {
	for at := 0; at+4 <= len(b); {
		n := int(le.Uint16(b[at:]))
		if n < 2 || at+2+n > len(b) {
			return errCut
		}
		if err := each(record{le.Uint16(b[at+2:]), b[at+4 : at+2+n], at + 4}); err != nil {
			return err
		}
		at += 2 + n
	}
	return nil
}

// fields reads a record from its start to its end. Behind the end, all is zero.
type fields struct {
	b   []byte
	cut bool
}

func (f *fields) take(n int) []byte {
	if n > len(f.b) {
		f.b, f.cut = nil, true
		return make([]byte, n)
	}
	b := f.b[:n]
	f.b = f.b[n:]
	return b
}

func (f *fields) u8() uint8   { return f.take(1)[0] }
func (f *fields) u16() uint16 { return le.Uint16(f.take(2)) }
func (f *fields) u32() uint32 { return le.Uint32(f.take(4)) }

func (f *fields) text() string {
	s, rest, ok := bytes.Cut(f.b, []byte{0})
	f.b, f.cut = rest, f.cut || !ok
	return string(s)
}

// number reads one that says itself how long it is.
func (f *fields) number() int64 {
	n := f.u16()
	if n < 0x8000 {
		return int64(n)
	}
	switch n {
	case 0x8000:
		return int64(int8(f.u8()))
	case 0x8001:
		return int64(int16(f.u16()))
	case 0x8002:
		return int64(f.u16())
	case 0x8003:
		return int64(int32(f.u32()))
	case 0x8004:
		return int64(f.u32())
	case 0x8009, 0x800a:
		return int64(le.Uint64(f.take(8)))
	}
	f.cut = true
	return 0
}

// pad skips what fills up to the next member of a list.
func (f *fields) pad() {
	for len(f.b) > 0 && f.b[0] >= 0xf0 {
		f.take(max(int(f.b[0]&15), 1))
	}
}

const firstType = 0x1000 // those below stand for a number or a pointer to one

// table has the types of a file by their number.
type table struct {
	all    []record
	full   map[string]uint32 // the whole class or enum with a name
	fields map[uint32][]field
}

func readTypes(b []byte) (*table, error) {
	t := &table{full: map[string]uint32{}, fields: map[uint32][]field{}}
	err := records(b, func(r record) error {
		switch r.kind {
		case lfTypeServer2:
			return errors.New("the types are in a PDB (/Zi), and not in the object file (/Z7)")
		case lfPrecomp:
			return errors.New("some of the types are in the object file of a precompiled header")
		}
		t.all = append(t.all, r)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i := range t.all {
		if c, ok := t.class(firstType + uint32(i)); ok && !c.declared {
			t.full[c.key()] = firstType + uint32(i)
		}
	}
	return t, nil
}

func (t *table) at(i uint32) *record {
	if i < firstType || i-firstType >= uint32(len(t.all)) {
		return nil
	}
	return &t.all[i-firstType]
}

// class is a struct, class, union or enum.
type class struct {
	kind         uint16
	declared     bool // only its name is known
	virtual      bool // it has virtual functions
	list         uint32
	under        uint32 // of an enum
	size         int64
	name, unique string
}

func (c *class) key() string {
	if c.unique != "" {
		return fmt.Sprint(c.kind == lfEnum, c.unique)
	}
	return fmt.Sprint(c.kind == lfEnum, c.name)
}

func (t *table) class(i uint32) (c class, ok bool) {
	r := t.at(i)
	if r == nil {
		return c, false
	}
	f := &fields{b: r.data}
	switch c.kind = r.kind; r.kind {
	default:
		return c, false
	case lfClass, lfStructure, lfInterface, lfUnion, lfEnum:
	}
	f.u16()
	const declared, unique = 0x80, 0x200
	props := f.u16()
	c.declared = props&declared != 0
	switch r.kind {
	case lfEnum:
		c.under, c.list = f.u32(), f.u32()
	case lfUnion:
		c.list, c.size = f.u32(), f.number()
	default:
		c.list = f.u32()
		f.u32()
		c.virtual, c.size = f.u32() != 0, f.number()
	}
	if c.name = f.text(); props&unique != 0 {
		c.unique = f.text()
	}
	return c, !f.cut
}

// whole returns the number of a type's definition, if this file has it.
func (t *table) whole(i uint32) uint32 {
	if c, ok := t.class(i); ok && c.declared {
		if full, ok := t.full[c.key()]; ok {
			return full
		}
	}
	return i
}

// field is a member of a class, or a name of an enum.
type field struct {
	kind  uint16
	flags uint16
	typ   uint32
	off   int64 // or the value of a name
	name  string
}

// How a method is declared is in these bits of its flags.
const (
	methodKind = 7 << 2
	introduces = 4 << 2
	pureFirst  = 6 << 2
	static     = 2 << 2
	plain      = 0 << 2
	byCompiler = 1 << 8
)

// members lists what a class has, with the lists that go on with one that got too long.
func (t *table) members(list uint32) (out []field, err error) {
	if got, ok := t.fields[list]; ok {
		return got, nil
	}
	for at, n := list, 0; at != 0; n++ {
		r := t.at(at)
		if r == nil || r.kind != lfFieldList || n > len(t.all) {
			return nil, errCut
		}
		at = 0
		f := &fields{b: r.data}
		for f.pad(); len(f.b) > 0; f.pad() {
			m := field{kind: f.u16(), flags: f.u16()}
			switch m.kind {
			case lfBClass:
				m.typ, m.off = f.u32(), f.number()
			case lfVBClass, lfIVBClass:
				m.typ = f.u32()
				f.u32()
				m.off = f.number()<<32 | f.number() // where it is found, and not where it is
			case lfIndex:
				at = f.u32()
				continue
			case lfVFuncTab:
				m.typ = f.u32()
			case lfEnumerate:
				m.off, m.name = f.number(), f.text()
			case lfMember:
				m.typ, m.off, m.name = f.u32(), f.number(), f.text()
			case lfStMember, lfNestType:
				m.typ, m.name = f.u32(), f.text()
			case lfMethod:
				list, name := f.u32(), f.text()
				ms, err := t.methods(list)
				if err != nil {
					return nil, err
				}
				for _, m := range ms {
					m.name = name
					out = append(out, m)
				}
				continue
			case lfOneMethod:
				if m.typ = f.u32(); m.flags&methodKind == introduces || m.flags&methodKind == pureFirst {
					f.u32()
				}
				m.name = f.text()
			default:
				return nil, fmt.Errorf("the debug information has an unknown member %#x", m.kind)
			}
			out = append(out, m)
		}
		if f.cut {
			return nil, errCut
		}
	}
	t.fields[list] = out
	return out, nil
}

// methods lists those of one name.
func (t *table) methods(list uint32) (out []field, err error) {
	r := t.at(list)
	if r == nil || r.kind != lfMethodList {
		return nil, errCut
	}
	for f := (&fields{b: r.data}); len(f.b) >= 8; {
		m := field{kind: lfOneMethod, flags: f.u16()}
		f.u16()
		if m.typ = f.u32(); m.flags&methodKind == introduces || m.flags&methodKind == pureFirst {
			f.u32()
		}
		out = append(out, m)
	}
	return out, nil
}

// simple describes a type that has no record: the number of its kind is in the
// lower byte, and above it, how a pointer to it looks.
func simple(i uint32) (name string, size int64, code int64, pointer bool, ok bool) {
	const boolean, float, signed, signedChar, unsigned, unsignedChar, utf = 2, 4, 5, 6, 7, 8, 16
	kind, mode := i&0xff, i>>8
	s, ok := map[uint32]struct {
		name string
		size int64
		code int64
	}{
		0x00: {"", 0, 0}, 0x03: {"void", 0, 0}, 0x07: {"", 0, 0}, 0x08: {"HRESULT", 4, signed},
		0x10: {"signed char", 1, signedChar}, 0x20: {"unsigned char", 1, unsignedChar}, 0x68: {"signed char", 1, signedChar}, 0x69: {"unsigned char", 1, unsignedChar},
		0x70: {"char", 1, signedChar}, 0x71: {"wchar_t", 2, unsigned}, 0x7a: {"char16_t", 2, utf}, 0x7b: {"char32_t", 4, utf}, 0x7c: {"char8_t", 1, utf},
		0x11: {"short", 2, signed}, 0x21: {"unsigned short", 2, unsigned}, 0x72: {"short", 2, signed}, 0x73: {"unsigned short", 2, unsigned},
		0x12: {"long", 4, signed}, 0x22: {"unsigned long", 4, unsigned}, 0x74: {"int", 4, signed}, 0x75: {"unsigned int", 4, unsigned},
		0x13: {"long long", 8, signed}, 0x23: {"unsigned long long", 8, unsigned}, 0x76: {"long long", 8, signed}, 0x77: {"unsigned long long", 8, unsigned},
		0x14: {"__int128", 16, signed}, 0x24: {"unsigned __int128", 16, unsigned}, 0x78: {"__int128", 16, signed}, 0x79: {"unsigned __int128", 16, unsigned},
		0x30: {"bool", 1, boolean}, 0x31: {"bool", 2, boolean}, 0x32: {"bool", 4, boolean}, 0x33: {"bool", 8, boolean},
		0x46: {"_Float16", 2, float}, 0x40: {"float", 4, float}, 0x41: {"double", 8, float}, 0x42: {"long double", 10, float}, 0x43: {"__float128", 16, float},
		0x50: {"_Complex float", 8, 3}, 0x51: {"_Complex double", 16, 3},
	}[kind]
	if kind == 3 && mode == 1 { // 0x103
		return "std::nullptr_t", 8, unsigned, false, true
	}
	return s.name, s.size, s.code, mode != 0, ok && (mode == 0 || mode == 6)
}

// size returns how large a type is, or -1 if that isn't known.
func (t *table) size(i uint32) int64 {
	for range 64 {
		r := t.at(i)
		if r == nil {
			_, n, _, pointer, ok := simple(i)
			if pointer {
				return 8
			} else if !ok {
				return -1
			}
			return n
		}
		f := &fields{b: r.data}
		switch r.kind {
		case lfModifier, lfBitField:
			i = f.u32()
			continue
		case lfPointer:
			f.u32()
			return int64(f.u32() >> 13 & 63)
		case lfArray:
			f.u32()
			f.u32()
			return f.number()
		}
		c, ok := t.class(t.whole(i))
		if !ok || c.declared {
			return -1
		}
		if c.kind != lfEnum {
			return c.size
		}
		i = c.under
	}
	return -1
}

var operator = regexp.MustCompile(`^operator\W`)

// parts splits a name such as a::Box<b::Dot>::it.
func parts(name string) (out []string) {
	depth, from, quoted := 0, 0, 0
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c == '`':
			quoted++
		case c == '\'' && quoted > 0:
			quoted--
		case i == from && strings.HasPrefix(name[i:], call):
			i += len(call) - 1
		case i == from && operator.MatchString(name[i:]):
			i = len(name) // the last part, which can have any sign
		case c == '<' || c == '(' || c == '[' || c == '{':
			depth++
		case (c == '>' || c == ')' || c == ']' || c == '}') && depth > 0:
			depth--
		case c == ':' && depth == 0 && quoted == 0 && strings.HasPrefix(name[i:], "::"):
			out = append(out, name[from:i])
			from = i + 2
			i++
		}
	}
	return append(out, name[from:])
}
