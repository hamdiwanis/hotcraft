package layout

import (
	"cmp"
	"debug/dwarf"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// kind describes what isn't in a class's layout, but decides how functions
// get objects of it and how arrays of them are made: whether something has to
// run to copy or to destroy one.
func (d *data) kind(e *dwarf.Entry) string {
	const byValue = int64(5)
	how := e.Val(dwarf.AttrCalling) // clang says it
	if how == byValue {
		return "plain"
	}
	copied, destroyed := d.runs(e, 0)
	if how != nil {
		copied = true
	}
	return fmt.Sprintf("by reference %v, destroyed %v", copied || destroyed, destroyed)
}

// runs reports whether a class or a part of it has a copy or move constructor,
// or a destructor, that isn't the compiler's.
func (d *data) runs(e *dwarf.Entry, depth int) (copied, destroyed bool) {
	if !e.Children || depth > 16 {
		return false, false
	}
	class, _ := e.Val(dwarf.AttrName).(string)
	class, _, _ = strings.Cut(class, "<")
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for {
		m, err := r.Next()
		if err != nil || m == nil || m.Tag == 0 {
			return copied, destroyed
		}
		switch name, _ := m.Val(dwarf.AttrName).(string); m.Tag {
		case dwarf.TagSubprogram:
			if m.Val(dwarf.AttrArtificial) != nil || m.Val(dwarf.AttrDefaulted) != nil || m.Val(dwarf.AttrDeleted) != nil {
				break
			}
			destroyed = destroyed || strings.HasPrefix(name, "~")
			copied = copied || name == class && d.copies(m, e.Offset)
		case dwarf.TagInheritance, dwarf.TagMember:
			if static, _ := m.Val(dwarf.AttrExternal).(bool); static {
				break
			}
			if t := d.class(m); t != nil {
				c, x := d.runs(t, depth+1)
				copied, destroyed = copied || c, destroyed || x
			}
		}
		if m.Children {
			r.SkipChildren()
		}
	}
}

// copies reports whether a constructor's only parameter is a reference to
// another object of the class.
func (d *data) copies(fn *dwarf.Entry, class dwarf.Offset) bool {
	r := d.Reader()
	r.Seek(fn.Offset)
	r.Next()
	n, same := 0, false
	for fn.Children {
		p, err := r.Next()
		if err != nil || p == nil || p.Tag == 0 {
			break
		}
		if p.Tag != dwarf.TagFormalParameter || p.Val(dwarf.AttrArtificial) != nil {
			continue
		}
		n++
		off, _ := p.Val(dwarf.AttrType).(dwarf.Offset)
		m := d.Reader()
		m.Seek(off)
		ref, err := m.Next()
		if err != nil || ref == nil || ref.Tag != dwarf.TagReferenceType && ref.Tag != dwarf.TagRvalueReferenceType {
			continue
		}
		t := d.class(ref)
		same = t != nil && t.Offset == class
	}
	return n == 1 && same
}

// class returns the class that an entry's type is, or an array of, or nil.
func (d *data) class(e *dwarf.Entry) *dwarf.Entry {
	for range 16 {
		off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			return nil
		}
		r := d.Reader()
		r.Seek(off)
		t, err := r.Next()
		if err != nil || t == nil {
			return nil
		}
		switch t.Tag {
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			return t
		case dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagArrayType:
			e = t
		default:
			return nil
		}
	}
	return nil
}

// store notes the values of an enum that something in memory has the type of.
func (d *data) store(e, user *dwarf.Entry) error {
	name, in := d.enums[e.Offset], d.places[e.Offset]
	if name == "" {
		of, _ := user.Val(dwarf.AttrName).(string)
		name, in = "of "+cmp.Or(of, "an array"), d.owner
	}
	key := fmt.Sprint(name, e.Offset)
	if d.has[key] {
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
	if d.found != nil {
		*d.found = append(*d.found, sb.String())
	} else {
		d.stored.add("enum "+name, sb.String(), in)
		d.has[key] = true
	}
	return nil
}

// Renumbered says which name of an enum has another value than before, or
// returns "". If count is true, a last one that says how many there are may.
func Renumbered(old, new string, count bool) string {
	was, is := strings.Fields(old), strings.Fields(new)
	values := map[string]string{}
	for _, v := range was {
		n, v, _ := strings.Cut(v, "=")
		values[n] = v
	}
	for i, v := range is {
		n, v, _ := strings.Cut(v, "=")
		if o, ok := values[n]; ok && o != v && (!count || i < len(is)-1 || !strings.HasPrefix(was[len(was)-1], n+"=") || !counts(n, is)) {
			return fmt.Sprintf("%s was %s and is %s now", n, o, v)
		}
	}
	return ""
}

var camel = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// counts reports whether an enum's name says that it is no value of its own.
// END and SIZE don't: they may be a state or a column.
func counts(name string, all []string) bool {
	words := func(n string) string { return "_" + strings.ToUpper(camel.ReplaceAllString(n, "${1}_${2}")) + "_" }
	has := func(w string) bool {
		return slices.ContainsFunc(all, func(n string) bool { n, _, _ = strings.Cut(n, "="); return strings.Contains(words(n), w) })
	}
	switch n := words(name); {
	case strings.Contains(n, "_COUNT_"):
		return !has("_SUM_")
	case strings.Contains(n, "_MAX_"):
		return !has("_MIN_")
	case strings.Contains(n, "_LAST_"):
		return !has("_FIRST_")
	case strings.Contains(n, "_NUM_"):
		return !strings.HasSuffix(n, "_NUM_") && !has("_NUM_LOCK_") // a number, or a key
	}
	return false
}
