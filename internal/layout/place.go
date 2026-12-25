package layout

import (
	"bytes"
	"debug/dwarf"
	"slices"
	"strings"
)

// Debug opens the debug information of an object file, and returns where its
// functions are in there. In an ELF file every function begins at address 0 of
// its own section; here they get addresses of their own.
func Debug(object []byte) (*dwarf.Data, map[string]uint64, error) {
	d, names, err := functions(bytes.Clone(object))
	at := map[string]uint64{}
	for pc, ns := range names {
		for _, n := range ns {
			at[n] = pc
		}
	}
	return d, at, err
}

// Code is what the debug information says about code.
type Code struct {
	File    string
	Line    int
	Returns Returns
	Copies  bool // it gets the address of an argument that is passed by value
}

// Returns is what kind of value a function returns.
type Returns int

const (
	Unknown Returns = iota
	Nothing
	Scalar // a number or a pointer
	Object
)

// Find looks for the code at an address.
func Find(d *dwarf.Data, arch string, pc uint64) (p Code, ok bool) {
	r := d.Reader()
	unit, err := r.SeekPC(pc)
	if err != nil {
		return p, false
	}
	depth := 0 // how far it is inside of a function, which can have local classes and lambdas
	for {
		e, err := r.Next()
		if err != nil || e == nil || e.Tag == dwarf.TagCompileUnit {
			return p, false
		}
		in := depth > 0
		switch e.Tag {
		case 0:
			depth = max(depth-1, 0)
			continue
		case dwarf.TagNamespace:
		case dwarf.TagSubprogram:
			spans, _ := d.Ranges(e)
			if slices.ContainsFunc(spans, func(s [2]uint64) bool { return pc >= s[0] && pc < s[1] }) {
				p.Returns = returns(d, e)
				p.File, p.Line = line(d, unit, pc)
				lang, _ := unit.Val(dwarf.AttrLanguage).(int64)
				children(d, e, func(c *dwarf.Entry) {
					p.Copies = p.Copies || c.Tag == dwarf.TagFormalParameter && indirect(d, c, !cLanguages[lang], arch)
				})
				return p, true
			}
			in = true
		case dwarf.TagLexDwarfBlock, dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			if !in {
				r.SkipChildren()
				continue
			}
		default:
			r.SkipChildren()
			continue
		}
		if in && e.Children {
			depth++
		}
	}
}

// origin returns the declaration that an entry completes, or nil.
func origin(d *dwarf.Data, e *dwarf.Entry) *dwarf.Entry {
	for _, a := range []dwarf.Attr{dwarf.AttrSpecification, dwarf.AttrAbstractOrigin} {
		if off, ok := e.Val(a).(dwarf.Offset); ok {
			r := d.Reader()
			r.Seek(off)
			o, _ := r.Next()
			return o
		}
	}
	return nil
}

func returns(d *dwarf.Data, e *dwarf.Entry) Returns {
	for ; e != nil; e = origin(d, e) {
		t, ok := entryType(d, e)
		switch {
		case !ok:
			continue
		case t == nil:
			return Unknown
		}
		switch t.Tag {
		case dwarf.TagBaseType, dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType, dwarf.TagEnumerationType:
			if n, _ := t.Val(dwarf.AttrByteSize).(int64); n <= 8 {
				return Scalar
			}
		}
		return Object
	}
	return Nothing
}

// cLanguages has the DWARF numbers of the versions of C.
var cLanguages = map[int64]bool{1: true, 2: true, 0xc: true, 0x1d: true, 0x2c: true, 0x3e: true}

// indirect reports whether a parameter is an object that the caller keeps, so
// that the function may have changed it.
func indirect(d *dwarf.Data, e *dwarf.Entry, cpp bool, arch string) bool {
	for ; e != nil; e = origin(d, e) {
		if t, ok := entryType(d, e); ok {
			if t == nil || t.Tag != dwarf.TagStructType && t.Tag != dwarf.TagClassType && t.Tag != dwarf.TagUnionType {
				return t == nil
			}
			size, _ := t.Val(dwarf.AttrByteSize).(int64)
			_, floats := floats(d, t)
			return byReference(d, t, cpp) || arch == "arm64" && size > 16 && floats == 0
		}
	}
	return true
}

// entryType returns what the type of an entry is under its typedefs and
// qualifiers. It reports false if the entry has none.
func entryType(d *dwarf.Data, e *dwarf.Entry) (*dwarf.Entry, bool) {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok {
		return nil, false
	}
	for {
		r := d.Reader()
		r.Seek(off)
		t, err := r.Next()
		if err != nil || t == nil {
			return nil, true
		}
		switch t.Tag {
		case dwarf.TagTypedef, dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagRestrictType:
			if off, ok = t.Val(dwarf.AttrType).(dwarf.Offset); !ok {
				return nil, true // const void
			}
		default:
			return t, true
		}
	}
}

func children(d *dwarf.Data, e *dwarf.Entry, f func(*dwarf.Entry)) {
	if !e.Children {
		return
	}
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for c, err := r.Next(); err == nil && c != nil && c.Tag != 0; c, err = r.Next() {
		f(c)
		r.SkipChildren()
	}
}

// byReference reports whether objects of a class are passed by reference
// because copying or destroying them runs code.
func byReference(d *dwarf.Data, class *dwarf.Entry, cpp bool) (yes bool) {
	if class.Val(dwarf.AttrDeclaration) != nil {
		return true // nobody knows
	}
	if cc, ok := class.Val(dwarf.AttrCalling).(int64); ok {
		return cc == 4
	}
	if !cpp {
		return false
	}
	name, _ := class.Val(dwarf.AttrName).(string)
	name, _, _ = strings.Cut(name, "<")
	children(d, class, func(c *dwarf.Entry) {
		switch c.Tag {
		case dwarf.TagSubprogram:
			n, _ := c.Val(dwarf.AttrName).(string)
			yes = yes || n == name || strings.HasPrefix(n, "~") || c.Val(dwarf.AttrVirtuality) != nil
		case dwarf.TagMember, dwarf.TagInheritance:
			if t, _ := entryType(d, c); t != nil && (t.Tag == dwarf.TagStructType || t.Tag == dwarf.TagClassType) {
				yes = yes || byReference(d, t, cpp)
			}
		}
	})
	return yes
}

// floats counts the numbers in a structure that arm64 passes in vector
// registers: up to four of one floating-point type. It returns 0 for others.
func floats(d *dwarf.Data, t *dwarf.Entry) (size int64, n int) {
	children(d, t, func(c *dwarf.Entry) {
		if n < 0 || c.Tag != dwarf.TagMember && c.Tag != dwarf.TagInheritance || c.Val(dwarf.AttrExternal) != nil {
			return
		}
		m, _ := entryType(d, c)
		if m == nil {
			n = -1
			return
		}
		one, k := int64(0), 0
		switch m.Tag {
		case dwarf.TagBaseType:
			if e, _ := m.Val(dwarf.AttrEncoding).(int64); e == 4 {
				one, _ = m.Val(dwarf.AttrByteSize).(int64)
				k = 1
			}
		case dwarf.TagStructType, dwarf.TagClassType:
			one, k = floats(d, m)
		}
		if k == 0 || n > 0 && one != size {
			n = -1
			return
		}
		size, n = one, n+k
	})
	if n < 0 || n > 4 {
		return 0, 0
	}
	return size, n
}

func line(d *dwarf.Data, unit *dwarf.Entry, pc uint64) (string, int) {
	r, err := d.LineReader(unit)
	if err != nil || r == nil {
		return "", 0
	}
	var last, l dwarf.LineEntry
	last.EndSequence = true
	for r.Next(&l) == nil {
		if !last.EndSequence && last.File != nil && pc >= last.Address && pc < l.Address {
			return strings.Clone(last.File.Name), last.Line
		}
		last = l
	}
	return "", 0
}
