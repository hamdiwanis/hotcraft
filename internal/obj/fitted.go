package obj

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"slices"
	"strings"
)

// A pragma or an attribute can have gcc optimise a function of a file that
// isn't optimised otherwise. fmt's headers do that.

// frame is what gcc begins a function with if it doesn't optimise it: push
// %rbp, mov %rsp, %rbp.
var frame = []byte{0x55, 0x48, 0x89, 0xe5}

// fit finds such functions. They have no frame pointer, or have variables that
// aren't in one place all the time.
func (f *File) fit(b []byte) error {
	e, err := elf.NewFile(bytes.NewReader(b))
	if err != nil || e.Section(".debug_info") == nil {
		return nil // clang, the only one for Mach-O, has no such thing
	}
	lists := f.arm64 || slices.ContainsFunc(e.Sections, func(s *elf.Section) bool { return s.Name == ".debug_loclists" || s.Name == ".debug_loc" })
	bare := func(a *Atom) bool { return !bytes.Contains(a.Data[:min(len(a.Data), 64)], frame) }
	if !lists && !slices.ContainsFunc(f.Atoms, func(a *Atom) bool { return a.Kind == Text && !IsPart(a.Name()) && bare(a) }) {
		return nil
	}
	d, err := (&File{raw: b}).Debug()
	if err != nil {
		return err
	}
	at := map[uint64]*Atom{}
	for _, a := range f.Atoms {
		if a.Kind == Text {
			at[a.Addr] = a
		}
	}
	// Only optimised code jumps to another function instead of calling it.
	leaves := func(a *Atom) bool {
		return slices.ContainsFunc(a.Relocs, func(r Reloc) bool {
			return r.Kind == Call26 && a.Data[r.Off+3]>>2 == 5 && r.Sym.Atom != a
		})
	}
	gnu, omits := false, false
	var in []*Atom
	r := d.Reader()
	for {
		e, err := r.Next()
		if e == nil || err != nil {
			return err
		}
		if e.Tag == 0 {
			in = in[:max(0, len(in)-1)]
			continue
		}
		var a *Atom
		if n := len(in); n > 0 {
			a = in[n-1]
		}
		switch e.Tag {
		case dwarf.TagCompileUnit:
			by, _ := e.Val(dwarf.AttrProducer).(string)
			gnu, omits = strings.HasPrefix(by, "GNU "), f.arm64 || strings.Contains(by, " -fomit-frame-pointer") || strings.Contains(by, " -momit-leaf-frame-pointer")
		case dwarf.TagSubprogram:
			pc, _ := e.Val(dwarf.AttrLowpc).(uint64)
			if a = at[pc]; a == nil && e.Val(dwarf.AttrRanges) != nil {
				if rs, err := d.Ranges(e); err == nil && len(rs) > 0 {
					a = at[rs[0][0]]
				}
			}
			if a != nil && gnu && (!omits && bare(a) || f.arm64 && leaves(a)) {
				a.Fitted = true
			}
		case dwarf.TagVariable, dwarf.TagFormalParameter:
			l := e.AttrField(dwarf.AttrLocation)
			if a == nil || !gnu || l == nil {
				break
			}
			at, one := l.Val.([]byte)
			a.Fitted = a.Fitted || !one || omits && e.Tag == dwarf.TagFormalParameter && len(at) == 1 && at[0] >= 0x50 && at[0] < 0x70 // DW_OP_reg0 to 31
		}
		if e.Children {
			in = append(in, a)
		}
	}
}
