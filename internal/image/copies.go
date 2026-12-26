package image

import (
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"path/filepath"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
)

// Copies returns a source file that isn't among the known ones and has its own
// copies of functions from a header: inlined or static ones. It returns "" if
// there is none, or if the program doesn't say.
func (im *Image) Copies(header string, known map[string]bool) string {
	base := map[string]bool{}
	for k := range known {
		base[filepath.Base(k)] = true
	}
	strange := false
	for _, u := range im.units {
		n := filepath.Base(u.path)
		strange = strange || !base[n] && !strings.HasPrefix(n, "crt") && !strings.HasSuffix(n, ".o")
	}
	if !strange {
		return ""
	}
	d, info, order := im.dwarf()
	if d == nil {
		return ""
	}
	for at := 0; at+12 <= len(info); {
		size, head := int(order.Uint32(info[at:])), 11
		if v := order.Uint16(info[at+4:]); size >= 0xfffffff0 {
			return ""
		} else if v >= 5 {
			head = 12
			if t := info[at+6]; t == 4 || t == 5 { // a skeleton has an id
				head += 8
			}
		}
		if n := copies(d, dwarf.Offset(at+head), header, known); n != "" {
			return n
		}
		at += 4 + size
	}
	return ""
}

func (im *Image) dwarf() (*dwarf.Data, []byte, binary.ByteOrder) {
	if e, err := elf.Open(im.Path); err == nil {
		defer e.Close()
		if s := e.Section(".debug_info"); s != nil {
			b, _ := s.Data()
			d, _ := e.DWARF()
			return d, b, e.ByteOrder
		}
	} else if m, err := mac.Open(im.Path); err == nil {
		defer m.Close()
		if s := m.Section("__debug_info"); s != nil {
			b, _ := s.Data()
			d, _ := m.DWARF()
			return d, b, m.ByteOrder
		}
	}
	return nil, nil, nil
}

func copies(d *dwarf.Data, unit dwarf.Offset, header string, known map[string]bool) string {
	r := d.Reader()
	r.Seek(unit)
	cu, err := r.Next()
	if err != nil || cu == nil || cu.Tag != dwarf.TagCompileUnit {
		return ""
	}
	dir, _ := cu.Val(dwarf.AttrCompDir).(string)
	abs := func(p string) string {
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		return filepath.Clean(p)
	}
	name, _ := cu.Val(dwarf.AttrName).(string)
	if name = abs(name); known[name] {
		return ""
	}
	lines, err := d.LineReader(cu)
	if err != nil || lines == nil {
		return ""
	}
	file := map[int64]bool{}
	for i, f := range lines.Files() {
		if f != nil && abs(f.Name) == header {
			file[int64(i)] = true
		}
	}
	if len(file) == 0 {
		return ""
	}
	from := func(e *dwarf.Entry) bool {
		for range 3 {
			if n, ok := e.Val(dwarf.AttrDeclFile).(int64); ok {
				return file[n]
			}
			at, ok := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset)
			if !ok {
				if at, ok = e.Val(dwarf.AttrSpecification).(dwarf.Offset); !ok {
					return false
				}
			}
			r := d.Reader()
			r.Seek(at)
			if e, err = r.Next(); err != nil || e == nil {
				return false
			}
		}
		return false
	}
	for {
		e, err := r.Next()
		if err != nil || e == nil || e.Tag == dwarf.TagCompileUnit {
			return ""
		}
		own := e.Tag == dwarf.TagInlinedSubroutine
		if e.Tag == dwarf.TagSubprogram && e.Val(dwarf.AttrLowpc) != nil {
			external, _ := e.Val(dwarf.AttrExternal).(bool)
			own = !external && e.Val(dwarf.AttrAbstractOrigin) == nil && e.Val(dwarf.AttrSpecification) == nil
		}
		if own && from(e) {
			return name
		}
	}
}
