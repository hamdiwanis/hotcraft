package image

import (
	"bytes"
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// Copies returns a source file that isn't among the known ones and has its own
// copies of functions from a header: inlined or static ones. It returns "" if
// there is none, or if the program doesn't say.
func (im *Image) Copies(header string, known map[string]bool) string {
	base := map[string]bool{}
	for k := range known {
		base[filepath.Base(k)] = true
	}
	var strange []unit
	for _, u := range im.units {
		if n := filepath.Base(u.path); !base[n] && !strings.HasPrefix(n, "crt") && !strings.HasSuffix(n, ".o") {
			strange = append(strange, u)
		}
	}
	if len(strange) == 0 {
		return ""
	}
	if d, info, order := im.dwarf(); d != nil {
		return copiesIn(d, info, order, header, known)
	}
	for _, u := range strange { // macOS leaves it in the object files
		if d, info, order := objectDwarf(u.object); d != nil {
			if n := copiesIn(d, info, order, header, known); n != "" {
				return n
			}
		}
	}
	return ""
}

func copiesIn(d *dwarf.Data, info []byte, order binary.ByteOrder, header string, known map[string]bool) string {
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
	}
	return nil, nil, nil
}

func objectDwarf(path string) (*dwarf.Data, []byte, binary.ByteOrder) {
	b, err := readObject(path)
	if err != nil {
		return nil, nil, nil
	}
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, nil, nil
	}
	s := m.Section("__debug_info")
	if s == nil {
		return nil, nil, nil
	}
	info, _ := s.Data()
	d, _ := m.DWARF()
	return d, info, m.ByteOrder
}

// readObject reads a file, or one in an archive: "libx.a(y.o)".
func readObject(path string) ([]byte, error) {
	archive, member, in := strings.Cut(strings.TrimSuffix(path, ")"), ".a(")
	file := path
	if in {
		file = archive + ".a"
	}
	if err := obj.Regular(file); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(file)
	if !in {
		return b, err
	}
	if err != nil {
		return nil, err
	}
	b, _ = bytes.CutPrefix(b, []byte("!<arch>\n"))
	const head = 60
	for len(b) >= head {
		name := strings.TrimRight(string(b[:16]), " /")
		size, err := strconv.Atoi(strings.TrimSpace(string(b[48:58])))
		if b = b[head:]; err != nil || size < 0 || size > len(b) {
			break
		}
		file := b[:size]
		if n, err := strconv.Atoi(strings.TrimPrefix(name, "#1/")); err == nil && n >= 0 && n <= size { // the name comes first in the file
			name, file = strings.TrimRight(string(file[:n]), "\x00"), file[n:]
		}
		if name == member {
			return file, nil
		}
		b = b[min(size+size&1, len(b)):]
	}
	return nil, fmt.Errorf("%s has no %s", archive, member)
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
