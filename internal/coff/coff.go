// Package coff reads the object files of Windows, also those with more than
// 65,279 sections (/bigobj), which Go's own reader doesn't know.
package coff

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

var le = binary.LittleEndian

// What a relocation of x86-64 puts in its place.
const (
	None      = 0x0
	Addr64    = 0x1
	Addr32    = 0x2
	Addr32NB  = 0x3 // the distance from the start of the program's file in memory
	Rel32     = 0x4 // from the next byte on, and the five after it from up to five bytes later
	Rel32Plus = 0x9
	Section   = 0xa // the number of the section
	SecRel    = 0xb // the offset in the section
)

// Flags of a section.
const (
	Code     = 0x20
	Zero     = 0x80
	Info     = 0x200 // for the linker
	Remove   = 0x800 // not in the program
	Comdat   = 0x1000
	Overflow = 0x01000000 // the first relocation has their number
	Discard  = 0x02000000
	Write    = 0x80000000
)

// Storage classes of a symbol.
const (
	External     = 2
	Static       = 3
	Label        = 6
	Function     = 101 // where a function begins and ends
	File         = 103
	WeakExternal = 105
)

// Associative is the Selection of a section that is only in the program if another one is.
const Associative = 5

type Object struct {
	Machine  uint16
	Sections []*Piece
	Symbols  []*Symbol // by their number. What only belongs to the one before is nil
}

// A Piece is a section. Others count them from 1.
type Piece struct {
	Name      string
	Flags     uint32
	Size      uint32
	Data      []byte // nil if it's all zero
	Relocs    []Reloc
	Selection uint8 // how the linker picks one of several files' (COMDAT), or 0
	With      int   // the number of the section it belongs to, if it is Associative
	Key       *Symbol
}

type Reloc struct {
	Off, Symbol uint32
	Type        uint16
}

type Symbol struct {
	Name    string
	Value   uint32
	Section int // 0 if another file has it, and below 0 if it's in none
	Type    uint16
	Class   uint8
	Whole   bool // it stands for the section
	Instead int  // the symbol that is used if nobody has this one, or -1
}

// Align returns how the section has to be aligned.
func (p *Piece) Align() uint64 { return 1 << max(int(p.Flags>>20&15)-1, 0) }

// Is reports whether b may be an object file of Windows.
func Is(b []byte) bool {
	return len(b) >= 20 && (le.Uint16(b) == amd64 || le.Uint16(b) == arm64) || big(b)
}

const (
	amd64 = 0x8664
	arm64 = 0xaa64
)

// ARM64 is the Machine of an object file for ARM.
const ARM64 = arm64

const bigHeader = 56

var bigClass = []byte{0xc7, 0xa1, 0xba, 0xd1, 0xee, 0xba, 0xa9, 0x4b, 0xaf, 0x20, 0xfa, 0xf6, 0x6a, 0xa4, 0xdc, 0xb8}

func big(b []byte) bool {
	return len(b) >= bigHeader && le.Uint32(b) == 0xffff0000 && bytes.Equal(b[12:28], bigClass)
}

var errCut = errors.New("the file is cut off")

// Read reads an object file, without copying what is in its sections.
func Read(b []byte) (*Object, error) {
	o := &Object{}
	var sections, at, symbols, n uint32
	size := uint32(18)
	switch {
	case big(b):
		o.Machine = le.Uint16(b[6:])
		sections, symbols, n = le.Uint32(b[44:]), le.Uint32(b[48:]), le.Uint32(b[52:])
		at, size = bigHeader, 20
	case len(b) >= 4 && le.Uint32(b) == 0xffff0000:
		return nil, errors.New("it holds what the compiler keeps for the linker (/GL), and no code")
	case Is(b):
		o.Machine = le.Uint16(b)
		sections, symbols, n = uint32(le.Uint16(b[2:])), le.Uint32(b[8:]), le.Uint32(b[12:])
		at = 20 + uint32(le.Uint16(b[16:]))
	default:
		return nil, errors.New("not an object file of Windows")
	}
	part := func(at, n uint64) ([]byte, error) {
		if at > uint64(len(b)) || n > uint64(len(b))-at {
			return nil, errCut
		}
		return b[at : at+n : at+n], nil
	}
	table, err := part(uint64(symbols), uint64(n)*uint64(size))
	if err != nil {
		return nil, err
	}
	var texts []byte
	if end := uint64(symbols) + uint64(len(table)); symbols > 0 && end+4 <= uint64(len(b)) {
		if texts, err = part(end, uint64(le.Uint32(b[end:]))); err != nil {
			return nil, err
		}
	}
	text := func(at uint64) (string, error) {
		if at >= uint64(len(texts)) {
			return "", errors.New("a name is missing")
		}
		s, _, _ := bytes.Cut(texts[at:], []byte{0})
		return string(s), nil
	}
	heads, err := part(uint64(at), uint64(sections)*40)
	if err != nil {
		return nil, err
	}
	for ; len(heads) > 0; heads = heads[40:] {
		p := &Piece{Size: le.Uint32(heads[16:]), Flags: le.Uint32(heads[36:])}
		if p.Name = short(heads[:8]); strings.HasPrefix(p.Name, "/") {
			at, err := offset(p.Name[1:])
			if err != nil {
				return nil, err
			}
			if p.Name, err = text(at); err != nil {
				return nil, err
			}
		}
		if p.Flags&Zero == 0 && p.Size > 0 {
			if p.Data, err = part(uint64(le.Uint32(heads[20:])), uint64(p.Size)); err != nil {
				return nil, err
			}
		}
		const entry = 10
		first, count := uint64(le.Uint32(heads[24:])), uint64(le.Uint16(heads[32:]))
		if p.Flags&Overflow != 0 && count == 0xffff {
			b, err := part(first, entry)
			if err != nil {
				return nil, err
			}
			if count = uint64(le.Uint32(b)); count == 0 {
				return nil, errCut
			}
			first, count = first+entry, count-1
		}
		rs, err := part(first, count*entry)
		if err != nil {
			return nil, err
		}
		for ; len(rs) > 0; rs = rs[entry:] {
			p.Relocs = append(p.Relocs, Reloc{le.Uint32(rs), le.Uint32(rs[4:]), le.Uint16(rs[8:])})
		}
		o.Sections = append(o.Sections, p)
	}
	o.Symbols = make([]*Symbol, n)
	for i := uint32(0); i < n; i++ {
		e := table[i*size:][:size]
		s := &Symbol{Name: short(e[:8]), Value: le.Uint32(e[8:]), Instead: -1}
		if le.Uint32(e) == 0 {
			if s.Name, err = text(uint64(le.Uint32(e[4:]))); err != nil {
				return nil, err
			}
		}
		rest := e[14:]
		if s.Section = int(int16(le.Uint16(e[12:]))); size == 20 {
			s.Section, rest = int(int32(le.Uint32(e[12:]))), e[16:]
		} else if le.Uint16(e[12:]) < 0xff00 {
			s.Section = int(le.Uint16(e[12:]))
		}
		s.Type, s.Class = le.Uint16(rest), rest[2]
		more := uint32(rest[3])
		if more > n-i-1 {
			return nil, errCut
		}
		if s.Section > len(o.Sections) {
			return nil, fmt.Errorf("the symbol %s is in a section that isn't there", s.Name)
		}
		o.Symbols[i] = s
		if s.Section > 0 {
			p := o.Sections[s.Section-1]
			if s.Class == Static && s.Value == 0 && more > 0 && s.Name == p.Name {
				aux := table[(i+1)*size:]
				s.Whole, p.Selection, p.With = true, aux[14], int(le.Uint16(aux[12:]))
				if size == 20 {
					p.With |= int(le.Uint16(aux[16:])) << 16
				}
			} else if p.Key == nil && p.Flags&Comdat != 0 && p.Selection != Associative && s.Class != Label {
				p.Key = s // the symbol after the section's own
			}
		}
		if s.Class == WeakExternal && more > 0 {
			s.Instead = int(le.Uint32(table[(i+1)*size:]))
		}
		i += more
	}
	for _, s := range o.Symbols {
		if s != nil && s.Instead >= 0 && (s.Instead >= len(o.Symbols) || o.Symbols[s.Instead] == nil) {
			return nil, fmt.Errorf("what stands in for %s isn't there", s.Name)
		}
	}
	for _, p := range o.Sections {
		for _, r := range p.Relocs {
			if int64(r.Symbol) >= int64(len(o.Symbols)) || o.Symbols[r.Symbol] == nil {
				return nil, fmt.Errorf("%s refers to something that isn't there", p.Name)
			}
		}
		if p.Selection == Associative && (p.With < 1 || p.With > len(o.Sections)) {
			return nil, fmt.Errorf("%s belongs to a section that isn't there", p.Name)
		}
	}
	return o, nil
}

func short(b []byte) string { return string(bytes.TrimRight(b, "\x00")) }

// offset reads where a long name of a section is: a decimal number, or after
// another slash six digits of a base of 64.
func offset(s string) (at uint64, err error) {
	s, coded := strings.CutPrefix(s, "/")
	if !coded {
		return strconv.ParseUint(s, 10, 32)
	}
	for _, c := range s {
		n := strings.IndexRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/", c)
		if n < 0 {
			return 0, errors.New("the name of a section can't be read")
		}
		at = at<<6 | uint64(n)
	}
	return at, nil
}
