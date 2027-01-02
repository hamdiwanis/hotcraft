package main

import (
	"bytes"
	"debug/pe"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// What a relocation of x86-64 puts in its place, as in Microsoft's description of COFF.
const (
	abs64     = 1    // the address
	fromImage = 3    // the distance from the start of the program's file in memory
	relative  = 4    // the distance from the next byte, and the five after it from up to five bytes later
	inSection = 0xb  // the offset in its section: how code finds thread-local variables
	section   = 0xa  // the number of the section, for debug information
	static    = 3    // the storage class of a symbol that only its file can use
	weak      = 105  // and of one that has another one as its stand-in
	isCode    = 0x20 // flags of a section
	isZero    = 0x80
)

type object struct {
	sections []*piece
	symbols  map[string]*symbol
}

// A piece is a section: with /Gy, each function has its own.
type piece struct {
	name   string
	flags  uint32
	data   []byte
	size   int
	align  uint64
	relocs []reloc
	names  []*symbol
}

type symbol struct {
	name  string
	in    *piece // nil if another file has it
	off   uint32
	local bool    // only its file can use it
	code  bool    // a function
	label bool    // a place inside of a function or table
	other *symbol // stands in for this one if nobody has it
}

type reloc struct {
	at   uint32
	kind uint16
	to   *symbol
}

func readObject(path string) (*object, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return nil, fmt.Errorf("%s isn't an object file for x86-64 in the usual form", path)
	}
	o := &object{symbols: map[string]*symbol{}}
	for _, s := range f.Sections {
		p := &piece{name: s.Name, flags: s.Characteristics, size: int(s.Size), align: 1 << max(int(s.Characteristics>>20&15)-1, 0)}
		if p.flags&isZero == 0 {
			if p.data, err = s.Data(); err != nil {
				return nil, err
			}
		}
		o.sections = append(o.sections, p)
	}
	at := make([]*symbol, len(f.COFFSymbols))
	others := map[*symbol]uint32{}
	for i := 0; i < len(at); i++ {
		c := f.COFFSymbols[i]
		name, err := c.FullName(f.StringTable)
		if err != nil {
			return nil, err
		}
		y := &symbol{name: name, off: c.Value, code: c.Type == 0x20, local: c.StorageClass == static, label: c.StorageClass == 6 || strings.HasPrefix(name, "$LN")}
		if c.SectionNumber > 0 {
			y.in = o.sections[c.SectionNumber-1]
			if c.NumberOfAuxSymbols > 0 && name == y.in.name {
				y.label = true // the section itself
			} else if !y.label {
				y.in.names = append(y.in.names, y)
			}
		}
		if c.StorageClass == weak && c.NumberOfAuxSymbols > 0 {
			others[y] = le.Uint32(f.COFFSymbols[i+1].Name[:])
		}
		at[i] = y
		if !y.label {
			o.symbols[name] = y
		}
		i += int(c.NumberOfAuxSymbols)
	}
	for y, i := range others {
		y.other = at[i]
	}
	for i, s := range f.Sections {
		for _, r := range s.Relocs {
			o.sections[i].relocs = append(o.sections[i].relocs, reloc{r.VirtualAddress, r.Type, at[r.SymbolTableIndex]})
		}
	}
	return o, nil
}

var inner = regexp.MustCompile(`^(\$|\?(catch|dtor|filt|fin)\$)`)

// part reports whether a symbol belongs to the code that refers to it: a place in a function, a catch
// block, what says how to leave a function, and a text. It is never looked for in the program.
func (s *symbol) part() bool {
	return s.label || s.in != nil && (inner.MatchString(s.name) || strings.HasPrefix(s.in.name, ".xdata"))
}

// text is what a name such as $SG123 stands for, up to the zeros before the next name.
func (s *symbol) text() []byte {
	end := uint32(len(s.in.data))
	for _, n := range s.in.names {
		if n.off > s.off {
			end = min(end, n.off)
		}
	}
	return bytes.TrimRight(s.in.data[s.off:end], "\x00")
}

// values are the sections with what a program has in its memory. Others are for the linker and for debuggers.
var values = regexp.MustCompile(`^\.(r?data|bss|tls|CRT)`)

// named are the pieces of code, or those of data, by name.
func (o *object) named(code bool) map[string]*piece {
	out := map[string]*piece{}
	for _, p := range o.sections {
		if (p.flags&isCode != 0) == code && len(p.names) > 0 && !p.names[0].part() && (code || values.MatchString(p.name)) {
			out[p.names[0].name] = p
		}
	}
	return out
}

type pair struct {
	was, is  *object
	compared map[*piece]bool
}

// same reports whether two pieces do the same, with all that belongs to them.
func (o *pair) same(p, q *piece) bool {
	if o.compared[p] {
		return true
	}
	o.compared[p] = true
	if p.size != q.size || !bytes.Equal(p.data, q.data) || !slices.EqualFunc(p.relocs, q.relocs, func(a, b reloc) bool {
		switch {
		case a.at != b.at || a.kind != b.kind || a.to.part() != b.to.part():
			return false
		case !a.to.part():
			return a.to.name == b.to.name
		case strings.HasPrefix(a.to.name, "$SG"):
			return bytes.Equal(a.to.text(), b.to.text())
		}
		return a.to.off == b.to.off && o.same(a.to.in, b.to.in)
	}) {
		return false
	}
	return slices.EqualFunc(o.was.unwinding(p), o.is.unwinding(q), o.same)
}

// changed are the names of the functions that differ. Other code may still call those that are gone,
// and then they go on as they were.
func changed(was, is *object) (names []string, err error) {
	for _, code := range []bool{false, true} {
		a, b := was.named(code), is.named(code)
		for _, name := range slices.Sorted(maps.Keys(a)) {
			if o := (&pair{was, is, map[*piece]bool{}}); b[name] == nil || o.same(a[name], b[name]) {
				continue
			}
			if !code {
				return nil, fmt.Errorf("%s has another size or initial value", name)
			}
			names = append(names, name)
		}
	}
	return names, nil
}

func (p *piece) unwinds() bool {
	return strings.HasPrefix(p.name, ".pdata") || strings.HasPrefix(p.name, ".xdata")
}

// unwinding are the pieces that say how to leave a function, and what it catches.
func (o *object) unwinding(fn *piece) (out []*piece) {
	for _, p := range o.sections {
		if strings.HasPrefix(p.name, ".pdata") && len(p.relocs) > 0 && p.relocs[0].to.in == fn {
			out = append(out, p)
		}
	}
	return out
}
