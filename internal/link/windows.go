package link

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const importPrefix = "__imp_"

// imported finds what only a program of Windows has: its start, and what code refers to by
// the place that has its address. If the program has no such place, bySlot makes one.
func (l *linker) imported(name string) (at uint64, ok bool, err error) {
	if name == "__ImageBase" {
		return l.Header, true, nil
	}
	of, ok := strings.CutPrefix(name, importPrefix)
	if !ok {
		return 0, false, nil
	}
	if k := l.Globals[of]; k != nil { // it is the program's own
		at, err = l.at(k, 0)
		return at, true, err
	}
	if at, err = l.lookup(of); err == nil && at == 0 {
		err = l.nowhere(of)
	}
	return at, true, err
}

// bySlot reports whether a symbol stands for a new place with what imported returned.
func (l *linker) bySlot(s *obj.Sym) bool {
	return l.Windows && s.Atom == nil && strings.HasPrefix(s.Name, importPrefix) && l.Globals[s.Name] == nil
}

// fromStart writes a distance from the start of the program. New code is behind it, and what
// a library has may be anywhere.
func (l *linker) fromStart(pl *place, r obj.Reloc, at, v uint64) error {
	if d := v - l.Header; d == uint64(uint32(d)) {
		le.PutUint32(l.bytes(at), uint32(d))
		return nil
	}
	if r.Add != 0 || r.Sym.Atom != nil {
		return farError(r.Sym.Name)
	}
	le.PutUint32(l.bytes(at), uint32(l.stub(pl.source, v)-l.Header))
	return nil
}

// unwindWindows writes the table that says how to leave the loaded functions, which the
// system searches from the middle.
func (l *linker) unwindWindows() error {
	type entry struct {
		pl *place
		r  *obj.Record
		at uint64
	}
	var all []entry
	for _, pl := range l.order {
		for _, f := range pl.file.Frames[pl.atom] {
			if len(f.FDE.Relocs) == 0 {
				return fmt.Errorf("%s has no entry for its unwind information", pl.atom.Name())
			}
			r := f.FDE.Relocs[0]
			all = append(all, entry{pl, f.FDE, pl.addr + r.Sym.Off + uint64(r.Add)})
		}
	}
	if len(all) == 0 {
		return nil
	}
	slices.SortStableFunc(all, func(a, b entry) int { return cmp.Compare(a.at, b.at) })
	l.patch.Data = pad(l.patch.Data, 8)
	start := l.patch.DataAddr + uint64(len(l.patch.Data))
	for _, e := range all {
		l.patch.Frames = append(l.patch.Frames, Frame{e.pl.addr, e.pl.addr + e.pl.atom.Size, l.patch.DataAddr + uint64(len(l.patch.Data))})
		l.patch.Data = append(l.patch.Data, e.r.Data...)
	}
	l.patch.Unwind, l.patch.UnwindLen = start, l.patch.DataAddr+uint64(len(l.patch.Data))-start
	for i, e := range all {
		for _, r := range e.r.Relocs {
			if err := l.apply(e.pl, r, l.patch.Frames[len(l.patch.Frames)-len(all)+i].Record, true); err != nil {
				return fmt.Errorf("unwind information of %s: %w", e.pl.atom.Name(), err)
			}
		}
	}
	return nil
}
