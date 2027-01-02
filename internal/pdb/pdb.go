// Package pdb reads the files in which Windows' linkers put the debug information
// of a program.
package pdb

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"slices"
	"sort"
)

var le = binary.LittleEndian

type File struct {
	ID      [16]byte // the program that it is for has the same
	Modules []Module
	Publics []Public
	Threads []Thread
	Strings []byte // names of files, by their offset

	spans   []span
	file    *os.File
	block   uint32
	streams []stream
}

type stream struct {
	size   uint32
	blocks []byte // their numbers
}

// Module is what an object file brought.
type Module struct {
	Name    string // the object file, or its name in Archive
	Archive string
	Parts   []Part

	stream                uint16
	symbols, older, lines uint32
	shared                []byte // the variables that other modules can use, as the symbols are
}

// Part is a piece of a module in a section of the program, counted from 1.
type Part struct {
	Section   uint16
	Off, Size uint32
	Code      bool
}

type span struct {
	Part
	module int
}

// Thread is a thread-local variable that other modules can use. Only the program
// says where they begin, and so which module this one is from: it goes to Add.
type Thread struct {
	Off    uint32
	Symbol []byte
}

// Public is a name that more than one object file can use.
type Public struct {
	Name    string
	Section uint16
	Off     uint32
	Func    bool
}

var errDamaged = errors.New("the PDB is damaged")

// The streams that have a fixed number.
const (
	about = 1
	types = 2
	debug = 3
	ids   = 4
)

func Open(path string) (_ *File, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	p := &File{file: file}
	defer func() {
		if x := recover(); x != nil {
			err = errDamaged
		}
		if err != nil {
			file.Close()
		}
	}()
	const magic = "Microsoft C/C++ MSF 7.00\r\n\x1aDS\x00\x00\x00"
	head := make([]byte, 56)
	if _, err := io.ReadFull(file, head); err != nil || string(head[:len(magic)]) != magic {
		return nil, errors.New(path + " isn't a PDB")
	}
	p.block = le.Uint32(head[32:])
	if p.block < 512 || p.block > 1<<16 || p.block&(p.block-1) != 0 {
		return nil, errDamaged
	}
	size, at := le.Uint32(head[44:]), le.Uint32(head[52:])
	list, err := p.join(stream{4 * p.count(size), le.AppendUint32(nil, at)})
	if err != nil {
		return nil, err
	}
	dir, err := p.join(stream{size, list})
	if err != nil {
		return nil, err
	}
	n := le.Uint32(dir)
	sizes, lists := dir[4:], dir[4+4*uint64(n):]
	for i := range n {
		s := stream{size: le.Uint32(sizes[4*i:])}
		if s.size == 1<<32-1 {
			s.size = 0
		}
		k := 4 * p.count(s.size)
		s.blocks, lists = lists[:k], lists[k:]
		p.streams = append(p.streams, s)
	}
	return p, p.read()
}

func (p *File) Close() error { return p.file.Close() }

func (p *File) count(size uint32) uint32 {
	return uint32((uint64(size) + uint64(p.block) - 1) / uint64(p.block))
}

// join reads a stream from the blocks that it is in. A list of blocks that is longer
// than one has to begin with the next ones, which every linker does.
func (p *File) join(s stream) ([]byte, error) {
	out := make([]byte, 0, min(s.size, 1<<26))
	for i := uint32(0); i < p.count(s.size); {
		var n, first uint32
		if 4*i < uint32(len(s.blocks)) {
			first = le.Uint32(s.blocks[4*i:])
		} else {
			return nil, errDamaged
		}
		for n = 1; i+n < p.count(s.size) && 4*(i+n) < uint32(len(s.blocks)) && le.Uint32(s.blocks[4*(i+n):]) == first+n; n++ {
		}
		b := make([]byte, min(uint64(n)*uint64(p.block), uint64(s.size)-uint64(len(out))))
		if _, err := p.file.ReadAt(b, int64(first)*int64(p.block)); err != nil {
			return nil, errDamaged
		}
		out, i = append(out, b...), i+n
	}
	return out, nil
}

func (p *File) stream(i int) ([]byte, error) {
	if i >= len(p.streams) {
		return nil, errDamaged
	}
	return p.join(p.streams[i])
}

func (p *File) read() error {
	head, err := p.stream(about)
	if err != nil {
		return err
	}
	copy(p.ID[:], head[12:28])
	if n, ok := named(head[28:], "/names"); ok {
		b, err := p.stream(n)
		if err != nil {
			return err
		}
		p.Strings = b[12 : 12+le.Uint32(b[8:])]
	}
	d, err := p.stream(debug)
	if err != nil {
		return err
	}
	const header = 64
	publics := int(le.Uint16(d[20:]))
	modules, parts := le.Uint32(d[24:]), le.Uint32(d[28:])
	if err := p.modules(d[header:][:modules]); err != nil {
		return err
	}
	if err := p.parts(d[header+modules:][:parts]); err != nil {
		return err
	}
	b, err := p.stream(publics)
	if err != nil {
		return err
	}
	for i, m := range p.Modules {
		for _, part := range m.Parts {
			if part.Size > 0 {
				p.spans = append(p.spans, span{part, i})
			}
		}
	}
	slices.SortFunc(p.spans, func(a, b span) int { return cmp.Or(cmp.Compare(a.Section, b.Section), cmp.Compare(a.Off, b.Off)) })
	const public, variable, threadLocal, function = 0x110e, 0x110d, 0x1113, 2
	for len(b) >= 4 {
		n := 2 + int(le.Uint16(b))
		switch le.Uint16(b[2:]) {
		case variable:
			p.Add(le.Uint16(b[12:]), le.Uint32(b[8:]), b[:n])
		case threadLocal:
			p.Threads = append(p.Threads, Thread{le.Uint32(b[8:]), b[:n]})
		case public:
			name, _, _ := bytes.Cut(b[14:n], []byte{0})
			p.Publics = append(p.Publics, Public{string(name), le.Uint16(b[12:]), le.Uint32(b[8:]), le.Uint32(b[4:])&function != 0})
		}
		b = b[n:]
	}
	return nil
}

// Add gives a symbol to the module that has a place.
func (p *File) Add(section uint16, off uint32, symbol []byte) {
	i := sort.Search(len(p.spans), func(i int) bool {
		s := p.spans[i]
		return s.Section > section || s.Section == section && s.Off > off
	}) - 1
	if i >= 0 && p.spans[i].Section == section && off-p.spans[i].Off < p.spans[i].Size {
		m := &p.Modules[p.spans[i].module]
		m.shared = append(m.shared, symbol...)
	}
}

// named finds a stream by its name: names, then a table of their places and of the streams.
func named(b []byte, name string) (int, bool) {
	size := le.Uint32(b)
	texts, b := b[4:4+size], b[4+size:]
	n := le.Uint32(b)
	b = b[8:]
	for range 2 { // which places of the table are taken, and which were
		b = b[4+4*le.Uint32(b):]
	}
	for range n {
		if t, _, _ := bytes.Cut(texts[le.Uint32(b):], []byte{0}); string(t) == name {
			return int(le.Uint32(b[4:])), true
		}
		b = b[8:]
	}
	return 0, false
}

func (p *File) modules(b []byte) error {
	const fixed = 64
	for at := 0; at+fixed <= len(b); {
		m := Module{stream: le.Uint16(b[at+34:]), symbols: le.Uint32(b[at+36:]), older: le.Uint32(b[at+40:]), lines: le.Uint32(b[at+44:])}
		name, rest, _ := bytes.Cut(b[at+fixed:], []byte{0})
		archive, _, _ := bytes.Cut(rest, []byte{0})
		if m.Name = string(name); string(archive) != m.Name {
			m.Archive = string(archive)
		}
		p.Modules = append(p.Modules, m)
		at += (fixed + len(name) + len(archive) + 2 + 3) &^ 3
	}
	return nil
}

func (p *File) parts(b []byte) error {
	const first, second = 0xeffe0000 + 19970605, 0xeffe0000 + 20140516
	if len(b) < 4 {
		return nil
	}
	size := map[uint32]int{first: 28, second: 32}[le.Uint32(b)]
	if size == 0 {
		return errors.New("the PDB has an unknown form")
	}
	const code = 0x20
	for b = b[4:]; len(b) >= size; b = b[size:] {
		if m := int(le.Uint16(b[16:])); m < len(p.Modules) {
			p.Modules[m].Parts = append(p.Modules[m].Parts, Part{le.Uint16(b), le.Uint32(b[4:]), le.Uint32(b[8:]), le.Uint32(b[12:])&code != 0})
		}
	}
	return nil
}

// Of returns the symbols of a module and where its code is in the sources.
func (p *File) Of(module int) (symbols, lines []byte, err error) {
	m := p.Modules[module]
	if m.stream == 1<<16-1 || m.symbols == 0 {
		return nil, nil, nil
	}
	b, err := p.stream(int(m.stream))
	if err != nil {
		return nil, nil, err
	}
	from := uint64(m.symbols) + uint64(m.older)
	if from+uint64(m.lines) > uint64(len(b)) {
		return nil, nil, errDamaged
	}
	return slices.Concat(b[:m.symbols], m.shared), b[from : from+uint64(m.lines)], nil
}

// Types returns the types of all modules, and the functions, texts and places that
// have numbers of their own.
func (p *File) Types() (all, other []byte, err error) {
	get := func(i int) ([]byte, error) {
		b, err := p.stream(i)
		if err != nil {
			return nil, err
		}
		if len(b) < 20 || uint64(le.Uint32(b[4:]))+uint64(le.Uint32(b[16:])) > uint64(len(b)) {
			return nil, errDamaged
		}
		if le.Uint32(b[8:]) != 0x1000 {
			return nil, errors.New("the PDB has an unknown form")
		}
		return b[le.Uint32(b[4:]):][:le.Uint32(b[16:])], nil
	}
	if all, err = get(types); err == nil {
		other, err = get(ids)
	}
	return all, other, err
}
