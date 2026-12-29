package obj

import (
	"bytes"
	"debug/elf"
	"encoding/binary"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/mangle"
)

// C++ keeps a temporary object for as long as the variable that has a reference
// to it: long &&x = 1. Compilers number those of a variable in the order of its
// initializer: _ZGR4devs_, _ZGR4devs0_ and so on.

func isTemp(a *Atom) bool {
	if a == nil || a.Kind == Text {
		return false
	}
	_, ok := mangle.Temporary(a.Name())
	return ok
}

// Loose returns the temporary objects that can change and that the program finds
// only by their number: the compiler left out the variable that leads to them, and
// there are several. It returns how many each variable has, too.
func (f *File) Loose(others map[string]int) (loose map[*Atom]bool, count map[string]int) {
	loose, count = map[*Atom]bool{}, map[string]int{}
	left := map[*Atom]string{}
	for _, a := range f.Atoms {
		if a.Kind == ROData || !isTemp(a) {
			continue
		}
		of, _ := mangle.Temporary(a.Name())
		count[of]++
		if v := f.Defs[of]; v == nil || v.Atom == nil {
			left[a] = of
		}
	}
	for a, of := range left {
		if max(count[of], others[of]) > 1 {
			loose[a] = true
		}
	}
	return loose, count
}

// referring returns an object in whose debug information references are
// pointers: debug/dwarf doesn't say what a reference leads to.
func referring(b []byte) []byte {
	var from, size uint64
	if bytes.HasPrefix(b, []byte("\x7fELF")) {
		e, err := elf.NewFile(bytes.NewReader(b))
		if err != nil {
			return b
		}
		s := e.Section(".debug_abbrev")
		if s == nil || s.Flags&elf.SHF_COMPRESSED != 0 {
			return b
		}
		from, size = s.Offset, s.FileSize
	} else {
		m, err := mac.NewFile(bytes.NewReader(b))
		if err != nil {
			return b
		}
		s := m.Section("__debug_abbrev")
		if s == nil {
			return b
		}
		from, size = uint64(s.Offset), s.Size
	}
	if from+size > uint64(len(b)) {
		return b
	}
	b = bytes.Clone(b)
	t, at := b[from:from+size], 0
	num := func() uint64 {
		v, n := binary.Uvarint(t[at:])
		if n <= 0 {
			at, n = len(t), 0
		}
		at += n
		return v
	}
	const pointer, reference, rvalue, implicit = 0x0f, 0x10, 0x42, 0x21
	for at < len(t) {
		if num() == 0 {
			continue // the end of a unit's
		}
		tag := at
		if v := num(); tag < len(t) && (v == reference || v == rvalue) {
			t[tag] = pointer
		}
		at++ // whether it has children
		for at < len(t) {
			attr, form := num(), num()
			if form == implicit {
				num() // a signed one has the same length
			}
			if attr == 0 && form == 0 {
				break
			}
		}
	}
	return b
}
