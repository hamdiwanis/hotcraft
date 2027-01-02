package codeview

import (
	"debug/dwarf"
	"fmt"
	"path"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/coff"
)

// Program has the types of a program, from its PDB.
type Program struct {
	types, ids *table
	texts      []byte
	lines      map[uint32]source
}

// NewProgram takes the types, what else has a number, and the names of files.
func NewProgram(types, ids, texts []byte) (*Program, error) {
	t, err := readTypes(types)
	if err != nil {
		return nil, err
	}
	other := &table{}
	if err := records(ids, func(r record) error { other.all = append(other.all, r); return nil }); err != nil {
		return nil, err
	}
	p := &Program{types: t, ids: other, texts: texts}
	m := newMaker(t, other)
	m.udtLines(func(r *record) (uint32, source, bool) {
		if r.kind != lfUDTSrcLine && r.kind != lfUDTModLine {
			return 0, source{}, false
		}
		f := &fields{b: r.data}
		of, name, line := f.u32(), f.u32(), f.u32()
		if r.kind == lfUDTSrcLine {
			return of, source{p.text(name), int64(line)}, true
		}
		return of, source{(&fields{b: texts[min(int(name), len(texts)):]}).text(), int64(line)}, true
	})
	p.lines = m.lines
	return p, nil
}

// text returns one that has a number.
func (p *Program) text(id uint32) string {
	r := p.ids.at(id)
	if r == nil || r.kind != lfStringID || len(r.data) < 4 {
		return ""
	}
	return (&fields{b: r.data[4:]}).text()
}

// Symbol is a function or a variable of a module. Its name is as in the source, with
// what it is in.
type Symbol struct {
	Name    string
	In      string // the function of a static variable
	Section uint16
	Off     uint32
	Size    uint32 // of a function
	Func    bool
	Thread  bool // Off is from where the thread-locals begin
	Global  bool // other modules can use it

	at    int // where its place is in the records
	place uint64
}

// Symbols lists those of a module, and its source file, if it says so.
func (p *Program) Symbols(b []byte) (out []Symbol, file string, err error) {
	if len(b) < 4 {
		return nil, "", nil
	}
	out, err = list(b[4:], func(id uint32) { file = p.source(id) })
	return out, file, err
}

// Statics lists the symbols of an object file, in the order in which a program has them.
func Statics(o *coff.Object) (out []Symbol, err error) {
	for _, s := range o.Sections {
		if s.Name != ".debug$S" || len(s.Data) < 4 {
			continue
		}
		to := map[uint32]*coff.Symbol{}
		for _, r := range s.Relocs {
			if r.Type == coff.SecRel {
				to[r.Off] = o.Symbols[r.Symbol]
			}
		}
		err := eachPart(s.Data[4:], func(kind uint32, at int, b []byte) error {
			if kind != partSymbols {
				return nil
			}
			more, err := list(b, func(uint32) {})
			for _, y := range more {
				if at := to[uint32(4+at+y.at)]; at != nil && at.Section > 0 {
					y.Section, y.Off = uint16(at.Section), y.Off+at.Value
					y.place = Address(at.Section, y.Off)
					out = append(out, y)
				}
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Place is the address of a symbol that Statics returned.
func (s *Symbol) Place() uint64 { return s.place }

// Unique gives each symbol that only its own file can use a name of its own: several
// functions, and variables in different blocks, can have the same one.
func Unique(list []Symbol) []string {
	out, seen := make([]string, len(list)), map[string]int{}
	for i, s := range list {
		if s.Global {
			continue
		}
		n := s.Name
		if s.In != "" {
			n = s.In + "::" + n
		}
		if seen[n]++; seen[n] > 1 {
			n += fmt.Sprint("#", seen[n])
		}
		out[i] = n
	}
	return out
}

// list reads symbols.
func list(b []byte, build func(id uint32)) (out []Symbol, err error) {
	var open []string
	in := func() string {
		if len(open) == 0 {
			return ""
		}
		return open[len(open)-1]
	}
	err = records(b, func(r record) error {
		f := &fields{b: r.data}
		switch r.kind {
		case sLProc32, sGProc32, sLProc32ID, sGProc32ID, sLProc32DPC, sLProc32DPCID:
			f.take(12)
			s := Symbol{Size: f.u32(), Func: true, Global: r.kind == sGProc32 || r.kind == sGProc32ID}
			f.take(12)
			s.at = r.at + 28
			s.Off, s.Section = f.u32(), f.u16()
			f.u8()
			s.Name = f.text()
			open = append(open, s.Name)
			out = append(out, s)
		case sBlock32, sInlineSite, sInlineSite2, sThunk32, sWith32, sSepCode:
			open = append(open, in())
		case sEnd, sProcIDEnd, sInlineEnd:
			if len(open) == 0 {
				return errCut
			}
			open = open[:len(open)-1]
		case sLData32, sGData32, sLThread32, sGThread32:
			f.u32()
			s := Symbol{In: in(), Thread: r.kind == sLThread32 || r.kind == sGThread32, Global: r.kind == sGData32 || r.kind == sGThread32}
			s.at = r.at + 4
			s.Off, s.Section = f.u32(), f.u16()
			if s.Name = f.text(); s.Name != "" { // a table of a switch has none
				out = append(out, s)
			}
		case sBuildInfo:
			build(f.u32())
		}
		return nil
	})
	return out, err
}

// source returns the file that a compiler was called for.
func (p *Program) source(id uint32) string {
	r := p.ids.at(id)
	if r == nil || r.kind != lfBuildInfo {
		return ""
	}
	const folder, file = 0, 2
	f := &fields{b: r.data}
	var texts []string
	for range min(f.u16(), 8) {
		texts = append(texts, p.text(f.u32()))
	}
	if len(texts) <= file || texts[file] == "" {
		return ""
	}
	return absolute(texts[folder], texts[file])
}

// absolute completes a path of Windows, or of a system that compiled for it.
func absolute(folder, file string) string {
	if strings.HasPrefix(file, "/") || strings.HasPrefix(file, `\\`) || len(file) > 1 && file[1] == ':' {
		return file
	}
	if strings.Contains(folder, `\`) {
		return strings.ReplaceAll(path.Clean(strings.ReplaceAll(folder+`\`+file, `\`, "/")), "/", `\`)
	}
	return path.Join(folder, file)
}

// Files returns the sources and headers of a module.
func (p *Program) Files(lines []byte) (out []string) {
	eachPart(lines, func(kind uint32, _ int, b []byte) error {
		for f := (&fields{b: b}); kind == partFiles && len(f.b) >= 6; {
			name, n := f.u32(), f.u8()
			f.take(1 + int(n))
			f.take(min((4-(6+int(n))&3)&3, len(f.b)))
			out = append(out, (&fields{b: p.texts[min(int(name), len(p.texts)):]}).text())
		}
		return nil
	})
	return out
}

// Unit gives a module's debug information. at turns a place of the program into an address,
// and names has those of the functions for the linker.
func (p *Program) Unit(symbols, lines []byte, at func(section uint16, off uint32) (uint64, bool), names map[uint64]string) (*dwarf.Data, error) {
	if len(symbols) < 4 {
		return nil, fmt.Errorf("no debug information")
	}
	m := newMaker(p.types, p.ids)
	m.lines, m.part = p.lines, true
	list := &fileList{texts: p.texts, at: map[string]int{}}
	m.index = list.number
	find := func(b []byte) place {
		return func(off int) (uint64, string, bool) {
			if off+6 > len(b) {
				return 0, "", false
			}
			to, ok := at(le.Uint16(b[off+4:]), le.Uint32(b[off:]))
			return to, names[to], ok
		}
	}
	spans, err := m.symbols(symbols[4:], find(symbols[4:]))
	if err != nil {
		return nil, err
	}
	var rows []row
	for _, want := range []uint32{partFiles, partLines} {
		err := eachPart(lines, func(kind uint32, _ int, b []byte) error {
			if kind != want {
				return nil
			} else if kind == partFiles {
				list.sums = b
				return nil
			}
			more, err := list.rows(b, find(b))
			rows = append(rows, more...)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return m.finish(list.names, rows, spans)
}
