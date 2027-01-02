package link

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/obj"
)

const (
	importPrefix = "__imp_"
	throwName    = "_CxxThrowException"
)

// imported finds what only a program of Windows has: its start, and what fromWindows
// makes something of.
func (l *linker) imported(name string) (at uint64, ok bool, err error) {
	of, slot := strings.CutPrefix(name, importPrefix)
	switch {
	case name == "__ImageBase":
		return l.Header, true, nil
	case name == throwName:
		of = "RaiseException"
	case !slot:
		return 0, false, nil
	case l.Globals[of] != nil: // it is the program's own
		at, err = l.at(l.Globals[of], 0)
		return at, true, err
	}
	if at, err = l.lookup(of); err == nil && at == 0 {
		err = l.nowhere(of)
	}
	return at, true, err
}

// fromWindows returns what code has to use for a symbol that is at an address: for some, a place
// with that address, or new code.
func (l *linker) fromWindows(pl *place, r obj.Reloc, at uint64) uint64 {
	switch s := r.Sym; {
	case s.Atom == nil && s.Name == throwName:
		return l.thrower(at)
	case s.Atom == nil && strings.HasPrefix(s.Name, importPrefix) && l.Globals[s.Name] == nil:
		return l.slot(at)
	}
	called := r.Kind == obj.PCRel32 && pl.atom.Kind == obj.Text && r.Off > 0 && pl.atom.Data[r.Off-1]&0xfe == 0xe8
	if !called && (r.Kind == obj.PCRel32 || r.Kind == obj.Abs64) && (at < l.patch.CodeAddr || at >= l.DataEnd) && !slices.Contains(l.patch.Taken, at) {
		l.patch.Taken = append(l.patch.Taken, at)
	}
	return at
}

// thrower returns what stands in for _CxxThrowException. Microsoft's asks Windows which file
// the description of the type is in, and new code is in none.
func (l *linker) thrower(raise uint64) uint64 {
	if l.throws != 0 {
		return l.throws
	}
	code := []byte{
		0x48, 0x83, 0xec, 0x48, // sub  rsp, 72
		0x48, 0xc7, 0x44, 0x24, 0x20, 0x20, 0x05, 0x93, 0x19, // mov  qword [rsp+32], 0x19930520
		0x48, 0x89, 0x4c, 0x24, 0x28, // mov  [rsp+40], rcx: the object
		0x48, 0x89, 0x54, 0x24, 0x30, // mov  [rsp+48], rdx: its type
		0x48, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, // mov  rax, the program's file
		0x48, 0x89, 0x44, 0x24, 0x38, // mov  [rsp+56], rax
		0xb9, 0x63, 0x73, 0x6d, 0xe0, // mov  ecx, 0xe06d7363
		0xba, 1, 0, 0, 0, // mov  edx, 1: it can't be continued
		0x41, 0xb8, 4, 0, 0, 0, // mov  r8d, 4
		0x4c, 0x8d, 0x4c, 0x24, 0x20, // lea  r9, [rsp+32]
		0x48, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, // mov  rax, RaiseException
		0xff, 0xd0, // call rax
		0xcc,
	}
	le.PutUint64(code[25:], l.Header)
	le.PutUint64(code[61:], raise)
	l.patch.Code = padCode(l.patch.Code, 16)
	l.throws = l.patch.CodeAddr + uint64(len(l.patch.Code))
	l.patch.Code = append(l.patch.Code, code...)
	l.patch.Data = pad(l.patch.Data, 4)
	info := l.patch.DataAddr + uint64(len(l.patch.Data))
	l.patch.Data = append(l.patch.Data, 1, 4, 1, 0, 4, 0x82, 0, 0) // after 4 bytes, the stack has 72 more
	for _, v := range []uint64{l.throws, l.throws + uint64(len(code)), info} {
		l.throwing = le.AppendUint32(l.throwing, uint32(v-l.Header))
	}
	return l.throws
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
	if l.throws != 0 {
		own := &place{addr: l.throws, atom: &obj.Atom{Size: uint64(le.Uint32(l.throwing[4:]) - le.Uint32(l.throwing))}}
		all = append(all, entry{own, &obj.Record{Data: l.throwing}, l.throws})
	}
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
