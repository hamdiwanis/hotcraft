// Package mac opens Mach-O files with the names of their symbols as they are.
// debug/macho leaves out the _ of every one that has a dot, so _loop.count
// looks like one of the labels that the compiler starts with an l.
package mac

import (
	"bytes"
	"debug/macho"
	"io"
	"os"
)

func NewFile(r io.ReaderAt) (*macho.File, error) {
	m, err := macho.NewFile(r)
	if err != nil {
		return nil, err
	}
	return m, name(m, r)
}

func Open(path string) (*macho.File, error) {
	m, err := macho.Open(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err == nil {
		err = name(m, f)
		f.Close()
	}
	if err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

func name(m *macho.File, r io.ReaderAt) error {
	if m.Symtab == nil {
		return nil
	}
	entry := 12
	if m.Magic == macho.Magic64 {
		entry = 16
	}
	var where [4]uint32 // debug/macho leaves its own copy of these empty
	for i := range where {
		where[i] = m.ByteOrder.Uint32(m.Symtab.LoadBytes[8+4*i:])
	}
	symbols, names := make([]byte, int(where[1])*entry), make([]byte, where[3])
	if _, err := r.ReadAt(symbols, int64(where[0])); err != nil && err != io.EOF {
		return err
	}
	if _, err := r.ReadAt(names, int64(where[2])); err != nil && err != io.EOF {
		return err
	}
	for i := range m.Symtab.Syms {
		s := &m.Symtab.Syms[i]
		if s.Name == "" {
			continue
		}
		at := m.ByteOrder.Uint32(symbols[i*entry:])
		if at < uint32(len(names)) && names[at] == '_' && bytes.HasPrefix(names[at+1:], []byte(s.Name+"\x00")) {
			s.Name = "_" + s.Name
		}
	}
	return nil
}
