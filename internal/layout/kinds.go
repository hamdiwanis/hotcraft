package layout

import (
	"cmp"
	"debug/dwarf"
	"fmt"
	"strings"
)

// store notes the values of an enum that something in memory has the type of.
func (d *data) store(e, user *dwarf.Entry) error {
	name := d.enums[e.Offset]
	if name == "" {
		of, _ := user.Val(dwarf.AttrName).(string)
		name = "of " + cmp.Or(of, "an array")
	}
	if d.stored["enum "+name] != "" {
		return nil
	}
	var sb strings.Builder
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for e.Children {
		m, err := r.Next()
		if err != nil {
			return err
		}
		if m == nil || m.Tag == 0 {
			break
		}
		if m.Tag == dwarf.TagEnumerator {
			fmt.Fprintf(&sb, "%v=%v ", m.Val(dwarf.AttrName), m.Val(dwarf.AttrConstValue))
		}
	}
	d.stored["enum "+name] = sb.String()
	return nil
}

// renumbered reports whether a name of an enum has another value than before.
// The last one may: it often says how many there are.
func renumbered(old, new string) bool {
	was, is := strings.Fields(old), strings.Fields(new)
	values := map[string]string{}
	for _, v := range was {
		n, v, _ := strings.Cut(v, "=")
		values[n] = v
	}
	for i, v := range is {
		n, v, _ := strings.Cut(v, "=")
		if o, ok := values[n]; ok && o != v && (i < len(is)-1 || !strings.HasPrefix(was[len(was)-1], n+"=")) {
			return true
		}
	}
	return false
}
