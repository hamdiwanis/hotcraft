package codeview

import (
	"bytes"
	"debug/dwarf"
	"encoding/binary"
	"fmt"
)

// A die is an entry of DWARF, with its attributes and what is in it.
type die struct {
	tag   dwarf.Tag
	attrs []attr
	kids  []*die
	at    uint32
}

// An attr has a string, a *die, a bool, an address (uint64), a number (int64) or a
// piece of memory ([]byte) that says where something is.
type attr struct {
	name dwarf.Attr
	val  any
}

func (d *die) set(name dwarf.Attr, val any) *die {
	d.attrs = append(d.attrs, attr{name, val})
	return d
}

func (d *die) add(tag dwarf.Tag) *die {
	k := &die{tag: tag}
	d.kids = append(d.kids, k)
	return k
}

func (d *die) named(name string) *die {
	if name == "" {
		return d
	}
	return d.set(dwarf.AttrName, name)
}

// As in the standard.
const (
	formAddr    = 0x01
	formString  = 0x08
	formRef4    = 0x13
	formSecOff  = 0x17
	formExprloc = 0x18
	formPresent = 0x19
	formSdata   = 0x0d

	opAddr   = 0x03
	opConst8 = 0x0e
	opTLS    = 0xe0
)

// lineTable marks the attribute that says where the table of lines is.
type lineTable struct{}

// written is a unit in the form that Go's reader takes.
func written(unit *die, lines []byte) (*dwarf.Data, error) {
	const header = 11
	var abbrev, info bytes.Buffer
	codes := map[string]int{}
	type ref struct {
		at int
		to *die
	}
	var refs []ref
	info.Write(make([]byte, header))
	uleb := func(b *bytes.Buffer, n uint64) { b.Write(binary.AppendUvarint(nil, n)) }
	var write func(d *die) error
	write = func(d *die) error {
		d.at = uint32(info.Len())
		var shape bytes.Buffer
		uleb(&shape, uint64(d.tag))
		shape.WriteByte(map[bool]byte{true: 1}[len(d.kids) > 0])
		for _, a := range d.attrs {
			form := uint64(0)
			switch a.val.(type) {
			case string:
				form = formString
			case *die:
				form = formRef4
			case bool:
				form = formPresent
			case uint64:
				form = formAddr
			case int64:
				form = formSdata
			case []byte:
				form = formExprloc
			case lineTable:
				form = formSecOff
			default:
				return fmt.Errorf("%v can't be written", a.name)
			}
			uleb(&shape, uint64(a.name))
			uleb(&shape, form)
		}
		shape.Write([]byte{0, 0})
		code := codes[shape.String()]
		if code == 0 {
			code = len(codes) + 1
			codes[shape.String()] = code
			uleb(&abbrev, uint64(code))
			abbrev.Write(shape.Bytes())
		}
		uleb(&info, uint64(code))
		for _, a := range d.attrs {
			switch v := a.val.(type) {
			case string:
				info.WriteString(v)
				info.WriteByte(0)
			case *die:
				refs = append(refs, ref{info.Len(), v})
				info.Write(make([]byte, 4))
			case uint64:
				info.Write(le.AppendUint64(nil, v))
			case int64:
				info.Write(sleb(v))
			case []byte:
				uleb(&info, uint64(len(v)))
				info.Write(v)
			case lineTable:
				info.Write(make([]byte, 4))
			}
		}
		for _, k := range d.kids {
			if err := write(k); err != nil {
				return err
			}
		}
		if len(d.kids) > 0 {
			info.WriteByte(0)
		}
		return nil
	}
	if err := write(unit); err != nil {
		return nil, err
	}
	abbrev.WriteByte(0)
	b := info.Bytes()
	le.PutUint32(b, uint32(len(b)-4))
	le.PutUint16(b[4:], 4)
	b[10] = 8
	for _, r := range refs {
		if r.to.at == 0 {
			return nil, fmt.Errorf("a type of the debug information is missing")
		}
		le.PutUint32(b[r.at:], r.to.at)
	}
	return dwarf.New(abbrev.Bytes(), nil, nil, b, lines, nil, nil, nil)
}

func sleb(v int64) (out []byte) {
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 && b&0x40 == 0 || v == -1 && b&0x40 != 0 {
			return append(out, b)
		}
		out = append(out, b|0x80)
	}
}

// A row says which line code is from.
type row struct {
	at   uint64
	file int // from 0 on
	line int
	end  bool // here, the code of a function ends
}

// lineProgram writes the table of the lines. Files are numbered from 1 in there.
func lineProgram(files []string, rows []row) []byte {
	var head bytes.Buffer
	head.Write([]byte{1, 1, 1, 0xfb, 14, 10})     // the smallest instruction, one in each, statements, the base and range of lines, where the short codes begin
	head.Write([]byte{0, 1, 1, 1, 1, 0, 0, 0, 1}) // how many numbers codes 1 to 9 have
	head.WriteByte(0)                             // no folders
	for _, f := range files {
		head.WriteString(f)
		head.Write([]byte{0, 0, 0, 0})
	}
	head.WriteByte(0)
	var code bytes.Buffer
	const extended, copyRow, advanceLine, setFile, endSequence, setAddress = 0, 1, 3, 4, 1, 2
	line, file := 1, 1
	for _, r := range rows {
		code.Write([]byte{extended, 9, setAddress})
		code.Write(le.AppendUint64(nil, r.at))
		if r.end {
			code.Write([]byte{extended, 1, endSequence})
			line, file = 1, 1
			continue
		}
		if r.file+1 != file {
			file = r.file + 1
			code.WriteByte(setFile)
			code.Write(binary.AppendUvarint(nil, uint64(file)))
		}
		code.WriteByte(advanceLine)
		code.Write(sleb(int64(r.line - line)))
		code.WriteByte(copyRow)
		line = r.line
	}
	out := le.AppendUint32(nil, uint32(2+4+head.Len()+code.Len()))
	out = le.AppendUint16(out, 4)
	out = le.AppendUint32(out, uint32(head.Len()))
	return append(append(out, head.Bytes()...), code.Bytes()...)
}
