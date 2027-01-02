package codeview

import (
	"cmp"
	"debug/dwarf"
	"errors"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/coff"
)

// Info is the debug information of an object file. Its names are those of coff.Steady.
type Info struct {
	*dwarf.Data // or nil, if the file has none

	Names map[uint64][]string // of what is at the addresses in there
}

// Address is where the debug information has a place of an object file. Each section
// has addresses of its own.
func Address(section int, off uint32) uint64 { return uint64(section)<<32 | uint64(off) }

// Parts of the symbols of a file.
const (
	partSymbols = 0xf1
	partLines   = 0xf2
	partTexts   = 0xf3
	partFiles   = 0xf4
	partIgnored = 0x80000000
)

// eachPart splits them.
func eachPart(b []byte, each func(kind uint32, at int, b []byte) error) error {
	for at := 0; at+8 <= len(b); {
		kind, n := le.Uint32(b[at:]), int(le.Uint32(b[at+4:]))
		at += 8
		if n > len(b)-at {
			return errCut
		}
		if kind&partIgnored == 0 {
			if err := each(kind, at, b[at:at+n]); err != nil {
				return err
			}
		}
		at += (n + 3) &^ 3
	}
	return nil
}

// Object reads the debug information of an object file that was compiled with /Z7.
func Object(o *coff.Object) (*Info, error) {
	const magic = 4
	out := &Info{Names: map[uint64][]string{}}
	var all []string
	for _, s := range o.Symbols {
		if s != nil && s.Section > 0 {
			all = append(all, s.Name)
		}
	}
	steady := coff.Steady(all)
	for _, s := range o.Symbols {
		if s != nil && s.Section > 0 && !s.Whole && s.Class != coff.Label {
			at := Address(s.Section, s.Value)
			out.Names[at] = append(out.Names[at], cmp.Or(steady[s.Name], s.Name))
		}
	}
	var types []byte
	var texts, files []byte
	for _, p := range o.Sections {
		if p.Name != ".debug$T" && p.Name != ".debug$S" && p.Name != ".debug$P" || len(p.Data) == 0 {
			continue
		}
		if len(p.Data) < 4 || le.Uint32(p.Data) != magic {
			return nil, errors.New("the debug information has an unknown form")
		}
		if p.Name != ".debug$S" {
			types = append(types, p.Data[4:]...)
			continue
		}
		err := eachPart(p.Data[4:], func(kind uint32, _ int, b []byte) error {
			switch kind {
			case partTexts:
				texts = b
			case partFiles:
				files = b
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if types == nil {
		return out, nil
	}
	t, err := readTypes(types)
	if err != nil {
		return nil, err
	}
	m := newMaker(t, t)
	list := &fileList{texts: texts, sums: files, at: map[string]int{}}
	m.index = list.number
	m.udtLines(func(r *record) (uint32, source, bool) {
		if r.kind != lfUDTSrcLine {
			return 0, source{}, false
		}
		f := &fields{b: r.data}
		of, name, line := f.u32(), f.u32(), f.u32()
		s := t.at(name)
		if s == nil || s.kind != lfStringID {
			return 0, source{}, false
		}
		return of, source{(&fields{b: s.data[4:]}).text(), int64(line)}, true
	})
	var spans []span
	var rows []row
	for _, p := range o.Sections {
		if p.Name != ".debug$S" || len(p.Data) == 0 {
			continue
		}
		to := map[uint32]*coff.Symbol{}
		for _, r := range p.Relocs {
			if r.Type == coff.SecRel {
				to[r.Off] = o.Symbols[r.Symbol]
			}
		}
		err := eachPart(p.Data[4:], func(kind uint32, at int, b []byte) error {
			find := func(off int) (uint64, string, bool) {
				s := to[uint32(4+at+off)]
				if s == nil || s.Section < 1 || off+4 > len(b) {
					return 0, "", false
				}
				place, name := Address(s.Section, s.Value+le.Uint32(b[off:])), cmp.Or(steady[s.Name], s.Name)
				if names := out.Names[place]; s.Whole || len(names) > 0 && !slices.Contains(names, name) {
					if name = ""; len(names) > 0 {
						name = names[0]
					}
				}
				return place, name, true
			}
			switch kind {
			case partSymbols:
				more, err := m.symbols(b, find)
				spans = append(spans, more...)
				return err
			case partLines:
				more, err := list.rows(b, find)
				rows = append(rows, more...)
				return err
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out.Data, err = m.finish(list.names, rows, spans)
	return out, err
}

// fileList numbers the sources.
type fileList struct {
	texts, sums []byte
	names       []string
	at          map[string]int
}

func (l *fileList) number(name string) int {
	n, ok := l.at[name]
	if !ok {
		n = len(l.names)
		l.names, l.at[name] = append(l.names, name), n
	}
	return n
}

// rows reads which lines the code of a function is from.
func (l *fileList) rows(b []byte, find place) (out []row, err error) {
	const columns, never = 1, 0xf00000 // the compiler's own code
	at, _, ok := find(0)
	if !ok {
		return nil, nil
	}
	f := &fields{b: b}
	f.take(6)
	flags, size := f.u16(), f.u32()
	for len(f.b) > 0 && !f.cut {
		file, n := f.u32(), f.u32()
		f.u32()
		if uint64(n)*8 > uint64(len(f.b)) || int(file) >= len(l.sums) {
			return nil, errCut
		}
		name := (&fields{b: l.texts[min(int((&fields{b: l.sums[file:]}).u32()), len(l.texts)):]}).text()
		i := l.number(name)
		for range n {
			off, line := f.u32(), int(f.u32()&0xffffff)
			if line < never {
				out = append(out, row{at: at + uint64(off), file: i, line: line})
			}
		}
		if flags&columns != 0 {
			f.take(int(n) * 4)
		}
	}
	if f.cut {
		return nil, errCut
	}
	return append(out, row{at: at + uint64(size), end: true}), nil
}

// CPlusPlus reports whether a name for the linker is one of C++.
func CPlusPlus(symbol string) bool { return strings.HasPrefix(symbol, "?") }
