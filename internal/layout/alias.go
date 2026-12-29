package layout

import (
	"debug/dwarf"
	"strings"
)

const means = " is "

// alias says which class a typedef leads to, or returns "".
func alias(d *data, e *dwarf.Entry) (string, error) {
	quiet := *d
	d, quiet.stored, quiet.has, quiet.found = &quiet, Types{}, map[string]bool{}, nil
	r, class := d.Reader(), ""
	for t := e; ; {
		off, ok := t.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			return "", nil
		}
		if class == "" {
			class = d.named[off]
		}
		r.Seek(off)
		var err error
		if t, err = r.Next(); err != nil || t == nil {
			return "", err
		}
		switch t.Tag {
		case dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagArrayType:
			continue
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
		default:
			return "", nil
		}
		if class == "" || nameless.MatchString(class) {
			return "", nil
		}
		name, err := typeName(d, e, true, 0)
		if err != nil {
			return "", err
		}
		l := class
		// An object goes on with the virtual functions of its own class.
		if t.Val(dwarf.AttrContainingType) == nil && t.Val(dwarf.AttrDeclaration) == nil {
			if l, err = describe(d, t); err != nil {
				return "", err
			}
		}
		i := strings.LastIndex(name, class)
		return name + means + name[:i] + l + name[i+len(class):], nil
	}
}

// Stands says which types an alias stood for and stands for, if that is clear.
func Stands(old, new string) string {
	was, _, _ := strings.Cut(old, means)
	is, _, _ := strings.Cut(new, means)
	if strings.Contains(old+new, "\n") || strings.Contains(was+is, "Type(") {
		return ""
	}
	return ": " + is + ", and not " + was
}

// OnlyMore reports whether one of the two has all that an alias stands for in the
// other: a use was added or removed, and the others mean the same.
func OnlyMore(old, new string) bool {
	set := func(all string) map[string]bool {
		out := map[string]bool{}
		for l := range strings.SplitSeq(all, "\n") {
			l, _, _ = strings.Cut(l, means)
			out[l] = true
		}
		return out
	}
	was, is := set(old), set(new)
	has := func(a, b map[string]bool) bool {
		for l := range b {
			if !a[l] {
				return false
			}
		}
		return true
	}
	return old != "" && new != "" && (has(was, is) || has(is, was))
}
