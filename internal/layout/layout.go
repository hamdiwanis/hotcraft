// Package layout reads the memory layout of a file's types from its debug
// information. Objects of a type whose layout changed already exist in the
// program with the old one, so such a change can't be patched in.
package layout

import (
	"debug/dwarf"
	"debug/elf"
	"debug/macho"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Types maps each named struct, class and union to a description of its
// layout, "variable NAME" to the type of each static or global variable, and
// "lambda SYMBOL" to the captures of the lambda with that body. gcc doesn't
// give the symbol; there it is "lambda in FUNCTION, number N".
type Types map[string]string

func Read(path string) (Types, error) {
	d, err := open(path)
	if err != nil {
		return nil, err
	}
	out := Types{}
	calls := &operators{class: map[dwarf.Offset]dwarf.Offset{}, body: map[dwarf.Offset]string{}, unnamed: map[string]string{}, count: map[string]int{}}
	if err := walk(d, d.Reader(), "", out, calls); err != nil {
		return nil, err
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
	return out, nil
}

// operators collects the operator() of unnamed classes, which is what a
// lambda is: where each is declared, and the symbol of its body.
type operators struct {
	class map[dwarf.Offset]dwarf.Offset // declaration to class
	body  map[dwarf.Offset]string       // declaration to symbol

	unnamed map[string]string // position to layout, for bodies without a symbol
	count   map[string]int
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

func open(path string) (*dwarf.Data, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if e, err := elf.NewFile(f); err == nil {
		return e.DWARF()
	}
	m, err := macho.NewFile(f)
	if err != nil {
		return nil, err
	}
	return m.DWARF()
}

// Changed lists the types whose layout differs, among those both files have.
func Changed(old, new Types) []string {
	var out []string
	for n, l := range new {
		if o, ok := old[n]; ok && o != l {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func walk(d *dwarf.Data, r *dwarf.Reader, scope string, out Types, calls *operators) error {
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
			if name != "" && !decl {
				l, err := describe(d, e)
				if err != nil {
					return err
				}
				out[scope+name] = l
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
					if n, _ := c.Val(dwarf.AttrName).(string); n == "operator()" && c.Val(dwarf.AttrLowpc) != nil && c.Val(dwarf.AttrLinkageName) == nil {
						l, err := describe(d, e)
						if err != nil {
							return err
						}
						fn := strings.TrimSuffix(scope, "::")
						calls.count[fn]++
						calls.unnamed[fmt.Sprintf("in %s, number %d", fn, calls.count[fn])] = l
					}
					if c.Children {
						m.SkipChildren()
					}
				}
			}
			inner += name + "::"
		case dwarf.TagNamespace:
			inner += name + "::"
		case dwarf.TagSubprogram:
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
		case dwarf.TagVariable:
			if loc, _ := e.Val(dwarf.AttrLocation).([]byte); name != "" && static(loc) {
				t, err := typeName(d, e, 0)
				if err != nil {
					return err
				}
				out["variable "+scope+name] = t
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
func describe(d *dwarf.Data, e *dwarf.Entry) (string, error) {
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
			t, err := typeName(d, m, 0)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&sb, "; %v %v @%v bits %v@%v", t, m.Val(dwarf.AttrName), at, m.Val(dwarf.AttrBitSize), m.Val(dwarf.AttrDataBitOffset))
		}
		if m.Children {
			r.SkipChildren()
		}
	}
}

func typeName(d *dwarf.Data, e *dwarf.Entry, depth int) (string, error) {
	off, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok {
		return "void", nil
	}
	r := d.Reader()
	r.Seek(off)
	t, err := r.Next()
	if err != nil || t == nil {
		return "?", err
	}
	name, _ := t.Val(dwarf.AttrName).(string)
	if name != "" && t.Tag != dwarf.TagTypedef {
		return fmt.Sprintf("%s/%v", name, t.Val(dwarf.AttrByteSize)), nil
	}
	if depth > 16 {
		return "...", nil
	}
	switch t.Tag {
	case dwarf.TagTypedef: // another name for the same layout
		return typeName(d, t, depth+1)
	case dwarf.TagStructType, dwarf.TagClassType, dwarf.TagUnionType:
		l, err := describe(d, t)
		return "{" + l + "}", err
	case dwarf.TagArrayType:
		el, err := typeName(d, t, depth+1)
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
	in, err := typeName(d, t, depth+1)
	return fmt.Sprintf("%v(%s)", t.Tag, in), err
}
