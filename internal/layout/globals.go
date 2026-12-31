package layout

import (
	"debug/dwarf"
	"path/filepath"

	"github.com/hamdiwanis/hotcraft/internal/shared"
)

// Global is where a variable outside functions is declared.
type Global struct {
	Name  string // the last part
	File  string
	Line  int
	Class bool // of class type, or an array of that
	Refer bool // a reference
}

// Globals returns a file's variables that have a fixed address, by symbol.
func Globals(path string) (map[string]Global, error) {
	out, err := globals(path)
	return shared.Keys(out), err
}

func globals(path string) (map[string]Global, error) {
	d, symbols, err := open(path)
	if err != nil {
		return nil, err
	}
	out := map[string]Global{}
	if d == nil {
		return out, nil // the source is empty
	}
	var all []*dwarf.LineFile
	for r := d.Reader(); ; {
		e, err := r.Next()
		if e == nil || err != nil {
			return out, err
		}
		switch e.Tag {
		case 0, dwarf.TagNamespace:
		case dwarf.TagCompileUnit:
			all = files(d, e)
		case dwarf.TagVariable:
			if loc, _ := e.Val(dwarf.AttrLocation).([]byte); static(loc) {
				if s := symbols.find(loc); s != "" {
					if out[s], err = global(d, e, all); err != nil {
						return nil, err
					}
				}
			}
			fallthrough
		default:
			if e.Children {
				r.SkipChildren()
			}
		}
	}
}

// global reads a variable's entry, and its declaration for what isn't there.
func global(d *dwarf.Data, e *dwarf.Entry, files []*dwarf.LineFile) (g Global, err error) {
	r := d.Reader()
	file, typ := int64(-1), false
	for e != nil {
		if n, ok := e.Val(dwarf.AttrName).(string); ok && g.Name == "" {
			g.Name = shared.String(n)
		}
		if l, ok := e.Val(dwarf.AttrDeclLine).(int64); ok && g.Line == 0 {
			g.Line = int(l)
		}
		if f, ok := e.Val(dwarf.AttrDeclFile).(int64); ok && file < 0 {
			file = f
		}
		if t, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok && !typ {
			typ = true
			if g.Class, g.Refer, err = kind(d, t); err != nil {
				return g, err
			}
		}
		spec, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
		if !ok {
			break
		}
		r.Seek(spec)
		if e, err = r.Next(); err != nil {
			return g, err
		}
	}
	if file >= 0 && file < int64(len(files)) && files[file] != nil {
		g.File = shared.String(filepath.Clean(files[file].Name))
	}
	return g, nil
}

func kind(d *dwarf.Data, at dwarf.Offset) (class, refer bool, err error) {
	r := d.Reader()
	for {
		r.Seek(at)
		t, err := r.Next()
		if err != nil || t == nil {
			return false, false, err
		}
		switch t.Tag {
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			return true, false, nil
		case dwarf.TagReferenceType, dwarf.TagRvalueReferenceType:
			return false, true, nil
		case dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagArrayType:
		default:
			return false, false, nil
		}
		next, ok := t.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			return false, false, nil
		}
		at = next
	}
}
