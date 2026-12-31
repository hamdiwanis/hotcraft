package link

import "debug/dwarf"

import (
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

type Loaded struct {
	Source string
	File   *obj.File
	Pieces []Piece
	Stubs  []uint64 // jumps to functions that are too far for a call

	Correct func(*dwarf.Data) error // for code that isn't as it was compiled

	l *linker
}

type Piece struct {
	*obj.Atom
	Addr uint64
	Data []byte // relocated
}

func (l *linker) loaded() []*Loaded {
	var out []*Loaded
	by := map[string]*Loaded{}
	for _, pl := range l.order {
		if l.apart[pl.file] != nil || pl.by != nil {
			continue
		}
		f := by[pl.source]
		if f == nil {
			f = &Loaded{Source: pl.source, File: pl.file, Stubs: l.uses[pl.source], l: l}
			by[pl.source] = f
			out = append(out, f)
		}
		f.Pieces = append(f.Pieces, Piece{pl.atom, pl.addr, l.bytes(pl.addr)[:pl.atom.Size]})
	}
	return out
}

// Address is false for functions that weren't loaded: the program's own are from another build.
func (f *Loaded) Address(s *obj.Sym) (uint64, bool) {
	if s.Atom == nil {
		k := f.l.Globals[s.Name]
		if k == nil {
			return 0, false
		}
		at, err := f.l.at(k, 0)
		return at, err == nil
	}
	if pl := f.l.placed[s.Atom]; pl != nil {
		return pl.addr + s.Off, true
	}
	if s.Atom.Kind == obj.Text {
		return 0, false
	}
	if k := f.l.find(f.Source, s.Atom); k != nil {
		at, err := f.l.at(k, s.Off)
		return at, err == nil
	}
	return 0, false
}
