package debug

import (
	"debug/dwarf"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/link"
	"github.com/hamdiwanis/hotcraft/internal/obj"
)

// inner lists the loaded functions again that gcc describes inside one that
// wasn't loaded, as gdb doesn't look in there.
func inner(f *link.Loaded, d *dwarf.Data, info, abbrev []byte) ([]byte, []byte) {
	if !slices.ContainsFunc(f.Pieces, func(a link.Piece) bool {
		return a.Kind == obj.Text && (strings.Contains(a.Name(), "ZZ") || strings.Contains(a.Name(), ".")) // or a function in a C function
	}) {
		return info, abbrev
	}
	const unit = 4
	last, end := abbrevs(abbrev, func(tag, attr uint64, at int) {})
	if len(info) < unit || uint64(le.Uint32(info))+unit != uint64(len(info)) || info[len(info)-1] != 0 || end != len(abbrev) {
		return info, abbrev
	}
	code := uleb(nil, last+1)
	var more []byte
	var lost []bool // for each entry that this one is in: isn't its function loaded?
	for r := d.Reader(); ; {
		e, err := r.Next()
		if err != nil {
			return info, abbrev
		} else if e == nil {
			break
		} else if e.Tag == 0 {
			lost = lost[:max(len(lost), 1)-1]
			continue
		}
		in := len(lost) > 0 && lost[len(lost)-1]
		if e.Tag == dwarf.TagSubprogram {
			low, _ := e.Val(dwarf.AttrLowpc).(uint64)
			size, _ := e.Val(dwarf.AttrHighpc).(int64)
			loaded := loads(f, low, low+uint64(size))
			if in && loaded {
				more = le.AppendUint32(append(more, code...), uint32(e.Offset))
				more = le.AppendUint64(le.AppendUint64(more, low), uint64(size))
			}
			in = !loaded
		}
		if e.Children {
			lost = append(lost, in)
		}
	}
	if more == nil {
		return info, abbrev
	}
	info = append(append(info[:len(info)-1:len(info)-1], more...), 0)
	le.PutUint32(info, uint32(len(info)-unit))
	return info, append(append(abbrev[:end-1:end-1], code...),
		0x2e, 0, // DW_TAG_subprogram, no children
		0x31, 0x13, // DW_AT_abstract_origin, DW_FORM_ref4
		0x11, 0x01, // DW_AT_low_pc, DW_FORM_addr
		0x12, 0x07, // DW_AT_high_pc, DW_FORM_data8
		0, 0, 0)
}
