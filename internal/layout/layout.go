// Package layout reads the memory layout of a file's types from its debug
// information. Objects of a type whose layout changed already exist in the
// program with the old one, so such a change can't be patched in.
package layout

import (
	"cmp"
	"debug/dwarf"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
)

// Types maps each named struct, class and union to a description of its
// layout, "variable NAME" to the type of each static or global variable,
// "function SYMBOL" to the types of its result and parameters, and
// "lambda SYMBOL" to the captures of the lambda with that body. gcc doesn't
// give the symbol; there it is "lambda in FUNCTION, number N".
//
// "object SYMBOL" is the name of a variable's own type, if that is one of
// these or an array of them, and "carries TYPE" is there for each type in a
// HOTCRAFT_CARRIES.
//
// "kind of TYPE" says how objects of a class are copied and destroyed, and
// "enum NAME" has the values of an enum that a variable or a member has.
type Types map[string]string

func Read(path string) (Types, error) {
	file, syms, err := open(path)
	if err != nil {
		return nil, err
	}
	if file == nil {
		return Types{}, nil // the source is empty
	}
	d := &data{Data: file, named: map[dwarf.Offset]string{}, enums: map[dwarf.Offset]string{}, stored: map[string]string{}}
	out := Types{}
	calls := &operators{declared: map[dwarf.Offset]declaration{}, class: map[dwarf.Offset]dwarf.Offset{}, body: map[dwarf.Offset]string{}, unnamed: map[string]string{}, count: map[string]int{},
		objects: objects{symbols: syms}}
	if err := walk(d, d.Reader(), "", out, calls); err != nil {
		return nil, err
	}
	for _, f := range calls.later {
		if err := f(); err != nil {
			return nil, err
		}
	}
	for n, l := range calls.unnamed {
		out["lambda "+n] = l
	}
	for decl, symbol := range calls.body {
		class, ok := calls.class[decl]
		if !ok {
			continue
		}
		r := d.Reader()
		r.Seek(class)
		e, err := r.Next()
		if err != nil {
			return nil, err
		}
		if out["lambda "+symbol], err = describe(d, e); err != nil {
			return nil, err
		}
	}
	err = calls.objects.add(d, out)
	maps.Copy(out, d.stored)
	return out, err
}

// data knows the full names of the types that have an entry, and of those
// that another file has.
type data struct {
	*dwarf.Data
	named  map[dwarf.Offset]string
	enums  map[dwarf.Offset]string
	stored map[string]string
	found  *[]string // gets the values of enums instead of stored
}

// operators collects the operator() of unnamed classes, which is what a
// lambda is: where each is declared, and the symbol of its body.
type operators struct {
	class map[dwarf.Offset]dwarf.Offset // declaration to class
	body  map[dwarf.Offset]string       // declaration to symbol

	unnamed map[string]string // position to layout, for bodies without a symbol
	count   map[string]int

	objects objects
	later   []func() error // descriptions, which need the names of all types

	// Variables of classes and namespaces may be declared in one place and
	// defined in another.
	declared map[dwarf.Offset]declaration
}

type declaration struct {
	scope string
	entry *dwarf.Entry
}

func (o *operators) variable(d *data, e *dwarf.Entry, scope, name string, out Types) (err error) {
	typed := e
	of, _ := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
	if decl, ok := o.declared[of]; ok {
		scope = decl.scope
		name, _ = decl.entry.Val(dwarf.AttrName).(string)
		if e.Val(dwarf.AttrType) == nil {
			typed = decl.entry
		}
	}
	loc, _ := e.Val(dwarf.AttrLocation).([]byte)
	// On arm64, compilers don't say where a thread-local is.
	if (static(loc) || e.Val(dwarf.AttrLocation) == nil && o.objects.threadLocal(name)) && o.objects.see(e, scope+name, loc) {
		out["variable "+scope+name], err = typeName(d, typed, false, 0)
	}
	return err
}

func (o *operators) describe(d *data, e *dwarf.Entry, out map[string]string, name string) {
	o.later = append(o.later, func() (err error) {
		out[name], err = describe(d, e)
		return err
	})
}

func (o *operators) member(class dwarf.Offset, m *dwarf.Entry) {
	if n, _ := m.Val(dwarf.AttrName).(string); m.Tag != dwarf.TagSubprogram || n != "operator()" {
		return
	}
	o.class[m.Offset] = class
	if s, _ := m.Val(dwarf.AttrLinkageName).(string); s != "" {
		o.body[m.Offset] = s
	}
}

// Changed lists the types whose layout differs, among those both files have.
func Changed(old, new Types) []string {
	var out []string
	for n, l := range new {
		if o, ok := old[n]; ok && o != l && !strings.HasPrefix(n, "object ") && (!strings.HasPrefix(n, "enum ") || renumbered(o, l, true)) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// After returns the types that a program may have objects of after a patch: also
// those that are gone from its source, because their objects aren't.
func After(old, new Types) Types {
	out := maps.Clone(new)
	for n, l := range old {
		if _, ok := new[n]; !ok && !strings.HasPrefix(n, "object ") && !strings.HasPrefix(n, "carries ") {
			out[n] = l
		}
	}
	return out
}

func walk(d *data, r *dwarf.Reader, scope string, out Types, calls *operators) error {
	for {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil || e.Tag == 0 {
			return nil
		}
		name, _ := e.Val(dwarf.AttrName).(string)
		inner := scope
		switch e.Tag {
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			decl, _ := e.Val(dwarf.AttrDeclaration).(bool)
			if name != "" {
				d.named[e.Offset] = scope + name
			}
			if name != "" && !decl {
				calls.describe(d, e, out, scope+name)
				out["kind of "+scope+name] = d.kind(e)
			}
			if name == "" && !decl && e.Children {
				m := d.Reader()
				m.Seek(e.Offset)
				m.Next()
				for {
					c, err := m.Next()
					if err != nil {
						return err
					}
					if c == nil || c.Tag == 0 {
						break
					}
					calls.member(e.Offset, c)
					if n, _ := c.Val(dwarf.AttrName).(string); n == "operator()" && (c.Val(dwarf.AttrLowpc) != nil || c.Val(dwarf.AttrInline) != nil) && c.Val(dwarf.AttrLinkageName) == nil {
						fn := strings.TrimSuffix(scope, "::")
						calls.count[fn]++
						calls.describe(d, e, calls.unnamed, fmt.Sprintf("in %s, number %d", fn, calls.count[fn]))
					}
					if c.Children {
						m.SkipChildren()
					}
				}
			}
			inner += name + "::"
		case dwarf.TagTypedef:
			if off, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok && d.enums[off] == "" {
				d.enums[off] = scope + name
			}
			t, err := unnamed(d, e)
			if err != nil {
				return err
			}
			if t != nil {
				d.named[e.Offset] = scope + name
				calls.describe(d, t, out, scope+name)
			}
			continue
		case dwarf.TagEnumerationType:
			if name != "" {
				d.enums[e.Offset] = scope + name
			}
			if e.Children {
				r.SkipChildren()
			}
			continue
		case dwarf.TagNamespace:
			inner += name + "::"
		case dwarf.TagSubprogram:
			if e.Val(dwarf.AttrLowpc) != nil {
				calls.later = append(calls.later, func() error { return function(d, e, out) })
			}
			spec, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
			if s, _ := e.Val(dwarf.AttrLinkageName).(string); ok && s != "" {
				calls.body[spec] = s
			}
			if ok && name == "" { // a member function: the name is with its declaration
				m := d.Reader()
				m.Seek(spec)
				if decl, err := m.Next(); err == nil && decl != nil {
					if name, _ = decl.Val(dwarf.AttrLinkageName).(string); name == "" {
						name, _ = decl.Val(dwarf.AttrName).(string)
					}
				}
			}
			inner += name + "::"
		case dwarf.TagCompileUnit, dwarf.TagLexDwarfBlock:
		case dwarf.TagVariable, dwarf.TagMember:
			if e.Tag == dwarf.TagMember || e.Val(dwarf.AttrDeclaration) != nil {
				calls.declared[e.Offset] = declaration{scope, e}
			} else {
				calls.later = append(calls.later, func() error { return calls.variable(d, e, scope, name, out) })
			}
			if e.Children {
				r.SkipChildren()
			}
			continue
		default:
			if e.Children {
				r.SkipChildren()
			}
			continue
		}
		if e.Children {
			if err := walk(d, r, inner, out, calls); err != nil {
				return err
			}
		}
	}
}

// function describes how a function is called.
func function(d *data, e *dwarf.Entry, out Types) error {
	decl, r := e, d.Reader()
	if at, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset); ok {
		r.Seek(at)
		var err error
		if decl, err = r.Next(); err != nil || decl == nil {
			return err
		}
	}
	name := ""
	for _, v := range []any{decl.Val(dwarf.AttrName), decl.Val(dwarf.AttrLinkageName), e.Val(dwarf.AttrLinkageName)} {
		if s, ok := v.(string); ok && s != "" {
			name = s
		}
	}
	if name == "" {
		return nil
	}
	// An enum that is only passed on isn't in memory.
	quiet := *d
	d, quiet.stored = &quiet, map[string]string{}
	how, err := typeName(d, decl, true, 0)
	if err != nil {
		return err
	}
	r.Seek(e.Offset)
	r.Next()
	for e.Children {
		c, err := r.Next()
		if err != nil {
			return err
		}
		if c == nil || c.Tag == 0 {
			break
		}
		switch c.Tag {
		case dwarf.TagFormalParameter:
			t, err := typeName(d, c, true, 0)
			if err != nil {
				return err
			}
			how += ", " + t
		case dwarf.TagUnspecifiedParameters:
			how += ", ..."
		}
		if c.Children {
			r.SkipChildren()
		}
	}
	out["function "+name] = how
	return nil
}

// static reports whether a variable's location is a fixed address or a
// thread-local, and not a place on the stack.
func static(loc []byte) bool {
	const addr, addrx, tls, gnuTLS = 0x03, 0xa1, 0x9b, 0xe0
	if len(loc) == 0 {
		return false
	}
	last := loc[len(loc)-1]
	return loc[0] == addr || loc[0] == addrx || last == tls || last == gnuTLS
}

// describe lists a type's size and its members' names, offsets and types.
// A member's own struct type is named, not expanded: it has its own entry.
func describe(d *data, e *dwarf.Entry) (string, error) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "size %v", e.Val(dwarf.AttrByteSize))
	if !e.Children {
		return sb.String(), nil
	}
	r := d.Reader()
	r.Seek(e.Offset)
	r.Next()
	for {
		m, err := r.Next()
		if err != nil {
			return "", err
		}
		if m == nil || m.Tag == 0 {
			return sb.String(), nil
		}
		if at := m.Val(dwarf.AttrDataMemberLoc); m.Tag == dwarf.TagInheritance || m.Tag == dwarf.TagMember && (at != nil || m.Val(dwarf.AttrDataBitOffset) != nil || e.Tag == dwarf.TagUnionType) {
			t, err := typeName(d, m, false, 0)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&sb, "; %v %v @%v bits %v@%v", t, m.Val(dwarf.AttrName), at, m.Val(dwarf.AttrBitSize), cmp.Or(m.Val(dwarf.AttrDataBitOffset), m.Val(dwarf.AttrBitOffset)))
		}
		if m.Children {
			r.SkipChildren()
		}
	}
}

// unnamed returns the struct, class or union that a typedef gives its only
// name, or nil.
func unnamed(d *data, e *dwarf.Entry) (*dwarf.Entry, error) {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok {
		return nil, nil
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil || t.Val(dwarf.AttrName) != nil || t.Tag != dwarf.TagStructType && t.Tag != dwarf.TagClassType && t.Tag != dwarf.TagUnionType {
		return nil, err
	}
	return t, nil
}

// typeName names the type of an entry. behind means behind a pointer, where
// const doesn't matter.
func typeName(d *data, e *dwarf.Entry, behind bool, depth int) (string, error) {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok {
		return "void", nil
	}
	if n := d.named[off]; n != "" { // it has an entry of its own
		return n, nil
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil {
		return "?", err
	}
	if t.Tag == dwarf.TagEnumerationType {
		if err := d.store(t, e); err != nil {
			return "", err
		}
	}
	if name, _ := t.Val(dwarf.AttrName).(string); name != "" && t.Tag != dwarf.TagTypedef {
		return fmt.Sprintf("%s/%v", name, t.Val(dwarf.AttrByteSize)), nil
	}
	if depth > 16 {
		return "...", nil
	}
	switch t.Tag {
	case dwarf.TagTypedef: // another name for the same layout
		return typeName(d, t, behind, depth+1)
	case dwarf.TagConstType, dwarf.TagVolatileType, dwarf.TagRestrictType:
		if behind {
			return typeName(d, t, behind, depth+1)
		}
	case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
		l, err := describe(d, t)
		return "{" + l + "}", err
	case dwarf.TagArrayType:
		el, err := typeName(d, t, behind, depth+1)
		if err != nil {
			return "", err
		}
		for t.Children {
			c, err := r.Next()
			if err != nil || c == nil || c.Tag == 0 {
				break
			}
			el += fmt.Sprintf("[%v,%v]", c.Val(dwarf.AttrCount), c.Val(dwarf.AttrUpperBound))
		}
		return el, nil
	}
	behind = behind || t.Tag == dwarf.TagPointerType || t.Tag == dwarf.TagReferenceType || t.Tag == dwarf.TagRvalueReferenceType
	in, err := typeName(d, t, behind, depth+1)
	return fmt.Sprintf("%v(%s)", t.Tag, in), err
}

// Type is the type of a variable with everything in it.
type Type struct {
	Name  string
	Size  int64    // or 0 if the debug information doesn't tell
	enums []string // the values of each one in it
}

// Same reports whether a value of one means the same as the other.
func (t Type) Same(o Type) bool {
	return t.Name == o.Name && t.Size == o.Size && slices.EqualFunc(t.enums, o.enums, func(a, b string) bool { return !renumbered(a, b, false) })
}

func TypeOf(d *dwarf.Data, e *dwarf.Entry) (t Type, err error) {
	t.Name, err = whole(&data{Data: d, found: &t.enums}, e, map[dwarf.Offset]bool{})
	t.Size = sizeOf(d, e, 0)
	return t, err
}

// whole names an entry's type and describes the structs in it.
func whole(d *data, e *dwarf.Entry, seen map[dwarf.Offset]bool) (string, error) {
	s, err := typeName(d, e, false, 0)
	if err != nil {
		return "", err
	}
	r := d.Reader()
	for {
		off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
		if !ok {
			return s, nil
		}
		r.Seek(off)
		if e, err = r.Next(); err != nil || e == nil {
			return s, err
		}
		switch e.Tag {
		case dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType, dwarf.TagPtrToMemberType:
			return s, nil // to something that stays where it is
		case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
			if seen[off] || !e.Children {
				return s, nil
			}
			seen[off] = true
			in, err := describe(d, e)
			if err != nil {
				return "", err
			}
			s += " {" + in
			for {
				m, err := r.Next()
				if err != nil {
					return "", err
				}
				if m == nil || m.Tag == 0 {
					return s + "}", nil
				}
				if m.Tag == dwarf.TagInheritance || m.Tag == dwarf.TagMember && (m.Val(dwarf.AttrDataMemberLoc) != nil || e.Tag == dwarf.TagUnionType) {
					in, err := whole(d, m, seen)
					if err != nil {
						return "", err
					}
					s += "; " + in
				}
				if m.Children {
					r.SkipChildren()
				}
			}
		}
	}
}

func sizeOf(d *dwarf.Data, e *dwarf.Entry, depth int) int64 {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok || depth > 16 {
		return 0
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil {
		return 0
	}
	if n, ok := t.Val(dwarf.AttrByteSize).(int64); ok {
		return n
	}
	switch t.Tag {
	case dwarf.TagPointerType, dwarf.TagReferenceType, dwarf.TagRvalueReferenceType:
		return int64(d.Reader().AddressSize())
	case dwarf.TagArrayType:
		n := sizeOf(d, t, depth+1)
		for t.Children {
			c, err := r.Next()
			if err != nil || c == nil || c.Tag == 0 {
				break
			}
			if count, ok := c.Val(dwarf.AttrCount).(int64); ok {
				n *= count
			} else if upper, ok := c.Val(dwarf.AttrUpperBound).(int64); ok {
				n *= upper + 1
			} else {
				return 0
			}
		}
		return n
	}
	return sizeOf(d, t, depth+1)
}
