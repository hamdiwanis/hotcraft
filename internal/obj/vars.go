package obj

import (
	"bytes"
	"cmp"
	"debug/dwarf"
	"debug/elf"
	"fmt"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/mac"
	"github.com/hamdiwanis/hotcraft/internal/mangle"
)

// What Vars says about a variable that has no memory of its own.
const (
	Constant = "constant" // it never changes, so its value is in the code
	Gone     = ""         // or in a register, or on the stack
)

// Stored reports whether a variable has memory of its own. Two files that say
// the same about a variable use that memory in the same way.
func Stored(place string) bool { return strings.HasPrefix(place, "at ") }

// Memory returns the symbol of a variable that Vars has a simple place for, or
// nil.
func (f *File) Memory(variable string) *Sym { return f.memory[variable] }

// SetMemory is for files that weren't read from an object.
func (f *File) SetMemory(variable, place string, s *Sym) {
	if f.memory == nil {
		f.memory = map[string]*Sym{}
	}
	f.Vars[variable], f.memory[variable] = place, s
}

// places finds what an address in the debug information stands for.
type places struct {
	info, addr []Reloc                                 // ELF: of the two sections
	find       func(addr uint64) (a *Atom, off uint64) // Mach-O
	table      []byte                                  // Mach-O: .debug_addr
}

// readVars reads where an optimised file's variables are. A compiler may
// leave one out, split it up or keep it in a smaller form, and the next
// compile may choose otherwise. Statics in C functions get their names from
// here too: other functions can have a copy of the code that uses them.
func (f *File) readVars(b []byte) error {
	if !slices.ContainsFunc(f.Atoms, func(a *Atom) bool { return a.Size > 0 }) {
		return nil // clang writes no debug information about nothing
	}
	d, err := debugInfo(b)
	if err != nil {
		return err
	}
	type found struct {
		scope, name string
		place       func() string
		atom        *Atom // that is the whole variable
		fixed       bool
	}
	var vars []found
	f.Funcs, f.Void = map[string]bool{}, map[string]bool{}
	if err := eachVariable(d, func(e *dwarf.Entry, n string) {
		f.Funcs[n] = true
		if e.Val(dwarf.AttrType) == nil && !typed(d, e) {
			f.Void[n] = true
		}
	}, func(e *dwarf.Entry, scope, n string, base uint64) {
		v := found{scope: scope, name: n, place: func() string { return Gone }, fixed: isConst(d, e)}
		if loc, ok := e.Val(dwarf.AttrLocation).([]byte); ok {
			if boolean(d, e) {
				loc = bytes.TrimSuffix(loc, sameBit)
			}
			var written bool
			v.place, v.atom, written = f.places.location(loc, uint64(e.Offset), base)
			v.fixed = v.fixed && !written
		} else if e.Val(dwarf.AttrConstValue) != nil {
			v.place = func() string { return Constant }
		}
		vars = append(vars, v)
	}); err != nil {
		return err
	}
	seen := map[string]int{}
	f.Vars = map[string]string{}
	for i, v := range vars {
		k := v.scope + v.name
		if seen[k]++; seen[k] > 1 {
			k += fmt.Sprint("#", seen[k])
		}
		if v.atom != nil && v.scope != "" {
			for _, n := range v.atom.Names {
				if m := numbered.FindStringSubmatch(n.Name); m != nil && !n.Global && m[1] == v.name {
					f.rename(n, strings.Replace(k, v.scope+v.name, v.name+"@"+strings.TrimSuffix(v.scope, "::"), 1))
				}
			}
		}
		vars[i].name = k
	}
	if err := f.nameLiterals(d); err != nil {
		return err
	}
	f.memory, f.Const = map[string]*Sym{}, map[string]bool{}
	for _, v := range vars {
		f.Vars[v.name] = v.place()
		if v.fixed {
			f.Const[v.name] = true
		}
		if v.atom != nil && len(v.atom.Names) > 0 {
			f.memory[v.name] = v.atom.Names[0]
		}
	}
	f.places = places{}
	return nil
}

// eachVariable calls function for each function that is defined, and variable for
// each variable, with the functions and namespaces it is in. Blocks don't count.
// base is where the file's addresses begin in .debug_addr.
func eachVariable(d *dwarf.Data, function func(e *dwarf.Entry, name string), variable func(e *dwarf.Entry, scope, name string, base uint64)) error {
	r := d.Reader()
	var scopes []string
	base := uint64(8)
	for {
		e, err := r.Next()
		if e == nil || err != nil {
			return err
		}
		if e.Tag == 0 {
			if len(scopes) > 0 {
				scopes = scopes[:len(scopes)-1]
			}
			continue
		}
		scope := ""
		if len(scopes) > 0 {
			scope = scopes[len(scopes)-1]
		}
		switch e.Tag {
		case dwarf.TagCompileUnit:
			if v, ok := e.Val(dwarf.AttrAddrBase).(int64); ok {
				base = uint64(v)
			}
		case dwarf.TagNamespace, dwarf.TagLexDwarfBlock:
			if n := named(d, e); n != "" {
				scope += n + "::"
			}
		case dwarf.TagSubprogram:
			n := named(d, e)
			if decl, _ := e.Val(dwarf.AttrDeclaration).(bool); decl || n == "" {
				r.SkipChildren()
				continue
			}
			function(e, n)
			scope += n + "::"
		case dwarf.TagVariable:
			if decl, _ := e.Val(dwarf.AttrDeclaration).(bool); !decl {
				if n := named(d, e); n != "" {
					variable(e, scope, n, base)
				}
			}
			r.SkipChildren()
			continue
		default:
			r.SkipChildren()
			continue
		}
		if e.Children {
			scopes = append(scopes, scope)
		}
	}
}

// owners returns the function that each numbered static is in. Others may have a
// copy of that function's code, or be inside of it.
func (f *File) owners(b []byte) map[*Atom]string {
	d, err := debugInfo(b)
	if err != nil {
		return nil
	}
	out, prefix := map[*Atom]string{}, ""
	if f.MachO {
		prefix = "_"
	}
	err = eachVariable(d, func(*dwarf.Entry, string) {}, func(e *dwarf.Entry, scope, _ string, base uint64) {
		if loc, _ := e.Val(dwarf.AttrLocation).([]byte); scope != "" && len(loc) > 0 {
			if _, a, _ := f.places.location(loc, uint64(e.Offset), base); a != nil {
				out[a] = prefix + strings.TrimSuffix(scope, "::")
			}
		}
	})
	if err != nil {
		return nil
	}
	return out
}

// sameBit is how clang describes a variable that it keeps as a byte with 0 or
// 1, for values of 0 and 1: deref_size 1, lit1, mul, lit0, plus, stack_value.
// For a bool that is what it was anyway.
var sameBit = []byte{0x94, 1, 0x31, 0x1e, 0x30, 0x22, 0x9f}

func boolean(d *dwarf.Data, e *dwarf.Entry) bool {
	t, _ := bare(d, e)
	_, is := t.(*dwarf.BoolType)
	return is
}

// isConst reports whether a variable is const, or an array of what is.
func isConst(d *dwarf.Data, e *dwarf.Entry) bool {
	_, is := bare(d, e)
	return is
}

// bare returns a variable's type without qualifiers and arrays, and whether it
// is const.
func bare(d *dwarf.Data, e *dwarf.Entry) (t dwarf.Type, fixed bool) {
	at, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if !ok {
		return nil, false
	}
	t, err := d.Type(at)
	if err != nil {
		return nil, false
	}
	for {
		switch u := t.(type) {
		case *dwarf.TypedefType:
			t = u.Type
		case *dwarf.QualType:
			t, fixed = u.Type, fixed || u.Qual == "const"
		case *dwarf.ArrayType:
			t = u.Type
		default:
			return t, fixed
		}
	}
}

// named returns the symbol or name of a definition, which may be with its
// declaration.
func named(d *dwarf.Data, e *dwarf.Entry) string {
	for range 2 {
		for _, a := range []dwarf.Attr{dwarf.AttrLinkageName, dwarf.AttrName} {
			if n, _ := e.Val(a).(string); n != "" {
				return mangle.Plain(n)
			}
		}
		at, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
		if !ok {
			break
		}
		r := d.Reader()
		r.Seek(at)
		var err error
		if e, err = r.Next(); err != nil || e == nil {
			break
		}
	}
	return ""
}

// Returns reports whether a function has a result.
func (f *File) Returns(a *Atom) bool {
	n, _, _ := strings.Cut(a.Name(), ".") // a copy for some callers
	if !f.Funcs[n] {
		n = strings.TrimPrefix(n, "_") // Mach-O
	}
	return !f.Void[n]
}

// typed reports whether the declaration of a function gives it a result.
func typed(d *dwarf.Data, e *dwarf.Entry) bool {
	at, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset)
	if !ok {
		return false
	}
	r := d.Reader()
	r.Seek(at)
	decl, err := r.Next()
	return err != nil || decl == nil || decl.Val(dwarf.AttrType) != nil
}

func debugInfo(b []byte) (*dwarf.Data, error) {
	if bytes.HasPrefix(b, []byte("\x7fELF")) {
		b, _, err := Spread(b, func(int, *elf.Section) uint64 { return 0 })
		if err != nil {
			return nil, err
		}
		e, err := elf.NewFile(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		return e.DWARF()
	}
	m, err := mac.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return m.DWARF()
}

// location describes a location expression, with symbols for the addresses in
// it. from is where its entry starts in .debug_info. The names are only known
// once the statics have theirs, so it returns a function. If the
// expression is just an address, whole is what is there.
func (p *places) location(loc []byte, from, base uint64) (text func() string, whole *Atom, written bool) {
	var refs []*Sym
	var sb strings.Builder
	add := func(r Reloc) {
		s := &Sym{Off: uint64(r.Add)}
		if r.Sym != nil {
			s.Name, s.Atom, s.Off = r.Sym.Name, r.Sym.Atom, s.Off+r.Sym.Off
		}
		refs = append(refs, s)
		written = written || s.Atom == nil || s.Atom.Kind != ROData
		sb.WriteString(" %s")
	}
	at := func(addr uint64) Reloc {
		a, off := p.find(addr)
		return Reloc{Sym: &Sym{Atom: a, Off: off}}
	}
	for len(loc) > 0 {
		op := loc[0]
		n := min(1+operand(op, loc[1:]), len(loc))
		switch {
		case (op == 0x03 || op == 0x0e) && n == 9 && p.find != nil: // DW_OP_addr, or const8u for a thread-local
			add(at(le.Uint64(loc[1:])))
		case op == 0x03 || op == 0x0e:
			// The next address in the section is this one.
			for _, r := range after(p.info, from+1) {
				if from = r.Off; r.Sym.Atom != nil || r.Sym.Name != "" {
					add(r)
					break
				}
			}
		case op == 0xa1 || op == 0xa2: // DW_OP_addrx, constx
			v, _ := readULEB(loc[1:])
			if v = base + v*8; p.find != nil && v+8 <= uint64(len(p.table)) {
				add(at(le.Uint64(p.table[v:])))
			} else {
				if r := after(p.addr, v); len(r) > 0 && r[0].Off == v {
					add(r[0])
				}
			}
		default:
			fmt.Fprintf(&sb, " %x", loc[:n])
		}
		loc = loc[n:]
	}
	if len(refs) == 0 {
		return func() string { return Gone }, nil, false
	}
	if len(refs) == 1 && sb.String() == " %s" && refs[0].Off == 0 {
		whole = refs[0].Atom
	}
	return func() string {
		var names []any
		for _, s := range refs {
			n := s.Name
			if s.Atom != nil {
				n = s.Atom.Name()
			}
			names = append(names, fmt.Sprintf("%s+%d", n, s.Off))
		}
		return fmt.Sprintf("at"+sb.String(), names...)
	}, whole, written
}

// after returns the relocations from an offset on.
func after(rs []Reloc, from uint64) []Reloc {
	i, _ := slices.BinarySearchFunc(rs, from, func(r Reloc, v uint64) int { return cmp.Compare(r.Off, v) })
	return rs[i:]
}

// operand returns the size of what follows an operation of a DWARF expression.
func operand(op byte, b []byte) int {
	switch {
	case op == 0x03 || op == 0x0e || op == 0x0f:
		return 8
	case op == 0x08 || op == 0x09 || op == 0x94: // const1, deref_size
		return 1
	case op == 0x0a || op == 0x0b:
		return 2
	case op == 0x0c || op == 0x0d:
		return 4
	case op == 0x10, op == 0x11, op == 0x23, op == 0x93, op == 0xa1, op == 0xa2, op >= 0x70 && op <= 0x91: // LEB128
		_, n := readULEB(b)
		return n
	}
	return 0
}

func readULEB(b []byte) (v uint64, n int) {
	for n < len(b) {
		c := b[n]
		v |= uint64(c&0x7f) << (7 * n)
		n++
		if c < 0x80 {
			break
		}
	}
	return v, n
}
