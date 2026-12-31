package obj

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"fmt"
	"regexp"
)

// Nested is a function inside another one, which only gcc has in C. It gets the
// address of that one's frame.
type Nested struct {
	In    string // the function around it, or "" if that isn't known
	Frame string // that function's variables: where they are, and their types
}

var inside = regexp.MustCompile(`^[^.]+\.\d+$`)

// nest finds these functions.
func (f *File) nest(b []byte) error {
	f.Nested = map[string]Nested{}
	for _, a := range f.Atoms {
		if a.Kind == Text && inside.MatchString(a.Name()) && !IsStartup(a.Name()) {
			f.Nested[a.Name()] = Nested{}
		}
	}
	if len(f.Nested) == 0 {
		return nil
	}
	if e, err := elf.NewFile(bytes.NewReader(b)); err != nil || e.Section(".debug_info") == nil {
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
	const fbreg = 0x91
	frames := map[*Atom]string{}
	var in []*Atom // for each open entry, its function
	r := d.Reader()
	for {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil {
			break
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
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			a = nil
		case dwarf.TagSubprogram:
			around := a
			a = nil
			if pc, ok := e.Val(dwarf.AttrLowpc).(uint64); ok {
				a = at[pc]
			}
			if a != nil && around != nil {
				if _, ok := f.Nested[a.Name()]; ok {
					f.Nested[a.Name()] = Nested{In: around.Name()}
				}
			}
		case dwarf.TagVariable, dwarf.TagFormalParameter:
			loc, _ := e.Val(dwarf.AttrLocation).([]byte)
			if off, ok := e.Val(dwarf.AttrType).(dwarf.Offset); a != nil && ok && len(loc) > 0 && loc[0] == fbreg {
				t, _ := d.Type(off)
				frames[a] += fmt.Sprintf("%v %v %x\n", e.Val(dwarf.AttrName), t, loc)
			}
		}
		if e.Children {
			in = append(in, a)
		}
	}
	for n, k := range f.Nested {
		if k.In != "" {
			k.Frame = frames[f.Defs[k.In].Atom]
			f.Nested[n] = k
		}
	}
	return nil
}
