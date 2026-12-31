package debug

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"io"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type start struct {
	at  int
	sym *obj.Sym
}

// lines keeps the loaded functions only. In Mach-O, one list covers all functions of a file.
func lines(f *link.Loaded, get func(string) []byte, starts []start) ([]byte, error) {
	b := append([]byte(nil), get(".debug_line")...)
	for i, s := range starts {
		le.PutUint64(b[s.at:], uint64(i+1)<<32)
	}
	h, err := header(b)
	if err != nil {
		return nil, err
	}
	d, err := dwarf.New(get(".debug_abbrev"), nil, nil, get(".debug_info"), b, nil, get(".debug_ranges"), get(".debug_str"))
	if err != nil {
		return nil, err
	}
	for _, n := range []string{".debug_addr", ".debug_line_str", ".debug_str_offsets", ".debug_rnglists"} {
		if err := d.AddSection(n, get(n)); err != nil {
			return nil, err
		}
	}
	cu, err := d.Reader().Next()
	if err != nil {
		return nil, err
	}
	r, err := d.LineReader(cu)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errors.New("no line table")
	}
	pieces := map[*obj.Atom]link.Piece{}
	for _, p := range f.Pieces {
		pieces[p.Atom] = p
	}
	index := map[*dwarf.LineFile]int{}
	for i, f := range r.Files() {
		if _, ok := index[f]; !ok {
			index[f] = i
		}
	}
	out := program{b: b[:h.start:h.start], stmt: h.stmt}
	var in *obj.Atom
	for {
		var e dwarf.LineEntry
		if err := r.Next(&e); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		i := int(e.Address>>32) - 1
		if i < 0 || i >= len(starts) {
			continue
		}
		s := starts[i].sym.Next(uint64(uint32(e.Address)))
		if in != nil && (e.EndSequence || s.Atom != in) {
			out.end(pieces[in].Addr + in.Size)
			in = nil
		}
		p, ok := pieces[s.Atom]
		if e.EndSequence || !ok {
			continue
		}
		if in == nil {
			in = s.Atom
			out.begin()
		}
		out.row(p.Addr+s.Off, index[e.File], &e)
	}
	le.PutUint32(out.b, uint32(len(out.b)-4))
	return out.b, nil
}

type lineHeader struct {
	start int
	stmt  bool
}

func header(b []byte) (h lineHeader, err error) {
	r := &reader{b: b}
	n := le.Uint32(r.skip(4))
	v := le.Uint16(r.skip(2))
	if r.bad || int(n)+4 != len(b) || v < 2 || v > 5 {
		return h, errors.New("unsupported line table")
	}
	if v == 5 {
		r.skip(2)
	}
	h.start = int(le.Uint32(r.skip(4))) + r.at
	r.skip(1)
	if v >= 4 {
		r.skip(1)
	}
	h.stmt = r.skip(1)[0] != 0
	r.skip(2)
	if ops := r.skip(1)[0]; r.bad || ops < 13 || h.start > len(b) {
		return h, errors.New("unsupported line table")
	}
	return h, nil
}

type program struct {
	b         []byte
	stmt      bool
	file      int
	line, col int
	is        bool
}

func (p *program) begin() { p.file, p.line, p.col, p.is = 1, 1, 0, p.stmt }

func (p *program) address(v uint64) { p.b = le.AppendUint64(append(p.b, 0, 9, 2), v) }

func (p *program) end(addr uint64) {
	p.address(addr)
	p.b = append(p.b, 0, 1, 1)
}

func (p *program) row(addr uint64, file int, e *dwarf.LineEntry) {
	p.address(addr)
	if file != p.file {
		p.b, p.file = uleb(append(p.b, 4), uint64(file)), file
	}
	if e.Line != p.line {
		p.b, p.line = sleb(append(p.b, 3), int64(e.Line-p.line)), e.Line
	}
	if e.Column != p.col {
		p.b, p.col = uleb(append(p.b, 5), uint64(e.Column)), e.Column
	}
	if e.IsStmt != p.is {
		p.b, p.is = append(p.b, 6), e.IsStmt
	}
	if e.PrologueEnd {
		p.b = append(p.b, 10)
	}
	if e.EpilogueBegin {
		p.b = append(p.b, 11)
	}
	p.b = append(p.b, 1)
}

func uleb(b []byte, v uint64) []byte {
	for ; v >= 0x80; v >>= 7 {
		b = append(b, byte(v)|0x80)
	}
	return append(b, byte(v))
}

func sleb(b []byte, v int64) []byte {
	for ; v < -64 || v >= 64; v >>= 7 {
		b = append(b, byte(v)|0x80)
	}
	return append(b, byte(v)&0x7f)
}

func Line(object []byte, pc uint64) (string, int) {
	e, err := elf.NewFile(bytes.NewReader(object))
	if err != nil {
		return "", 0
	}
	d, err := e.DWARF()
	if err != nil {
		return "", 0
	}
	cu, err := d.Reader().Next()
	if err != nil || cu == nil {
		return "", 0
	}
	r, err := d.LineReader(cu)
	if err != nil || r == nil {
		return "", 0
	}
	was := dwarf.LineEntry{EndSequence: true}
	for {
		var l dwarf.LineEntry
		if r.Next(&l) != nil {
			return "", 0
		}
		if !was.EndSequence && was.File != nil && was.Address <= pc && pc < l.Address {
			return was.File.Name, was.Line
		}
		was = l
	}
}
