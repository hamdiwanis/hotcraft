package obj

import (
	"bytes"
	"cmp"
	"debug/dwarf"
	"debug/elf"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hamdiwanis/hotcraft/internal/codeview"
	"github.com/hamdiwanis/hotcraft/internal/coff"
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
	if coff.Is(b) {
		return errors.New("hcc can't change optimised code on Windows yet")
	}
	d, err := debugInfo(b)
	if err != nil {
		return err
	}
	type found struct {
		scope, name string
		place       func() string
		all, parts  []*Sym // what it is made of, and what of that has its name
		further     uint64 // how far behind that it begins
		size        uint64
		atom        *Atom // that is the whole variable
		fixed, gone bool
	}
	var vars []found
	lost := map[string]int{} // how many of a name have no place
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
			v.place, v.atom, v.parts = f.places.location(loc, uint64(e.Offset), base)
			if at, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok {
				if t, err := d.Type(at); err == nil {
					v.size = uint64(max(t.Size(), 0))
				}
			}
			v.further, v.size = further(loc, v.size)
			v.fixed = v.fixed && !slices.ContainsFunc(v.parts, func(s *Sym) bool { return s.Atom == nil || s.Atom.Kind != ROData })
		} else if e.Val(dwarf.AttrConstValue) != nil {
			v.place = func() string { return Constant }
		} else {
			v.gone = true
			lost[n]++
		}
		vars = append(vars, v)
	}); err != nil {
		return err
	}
	for i := range vars {
		v := &vars[i]
		if s := f.threadLocal(v.name); v.gone && lost[v.name] == 1 && s != nil {
			v.place, v.atom, v.parts, v.size = func() string { return fmt.Sprintf("at %s+0", s.Atom.Name()) }, s.Atom, []*Sym{s}, s.Atom.Size
		}
	}
	functions, owners := map[string]string{}, map[*Atom]int{}
	members := map[*Atom][]mergedPart{}
	for i, v := range vars {
		vars[i].all = v.parts
		vars[i].parts = slices.DeleteFunc(slices.Clone(v.parts), func(s *Sym) bool { return s.Atom == nil || s.Off != 0 || !isOf(s.Atom.Name(), v.name) })
		for _, s := range vars[i].parts {
			if owners[s.Atom]++; functions[v.scope] == "" && nameless(v.scope) {
				functions[v.scope] = f.around(s.Atom.Name(), v.name)
			}
		}
	}
	seen := map[string]int{}
	f.Vars = map[string]string{}
	for i, v := range vars {
		if nameless(v.scope) {
			v.scope = cmp.Or(functions[v.scope], unknown) + "::"
		}
		k := v.scope + v.name
		seen[k]++
		for j, s := range v.parts {
			if owners[s.Atom] == 1 && v.scope != "" {
				part := ""
				if len(v.parts) > 1 {
					part = fmt.Sprint(".", j)
				}
				f.nameInFunction(s.Atom, strings.TrimSuffix(v.scope, "::"), v.name, seen[k], part)
			}
		}
		if seen[k] > 1 && !nameless(k) {
			k += fmt.Sprint("#", seen[k])
		}
		vars[i].name = k
		for _, s := range v.all {
			if s.Atom != nil && merged.MatchString(s.Atom.Name()) {
				members[s.Atom] = append(members[s.Atom], mergedPart{k, s.Off + v.further, v.size})
			}
		}
	}
	for _, a := range f.Atoms {
		if a.Kind != Text && merged.MatchString(a.Name()) {
			f.rename(a.Names[0], "__MergedGlobals@"+contents(members[a], a.Size))
		}
	}
	if err := f.nameLiterals(b); err != nil {
		return err
	}
	for _, a := range f.Atoms {
		if a.Kind == Text || a.Kind == ROData || owners[a] == 1 || owners[a] > 1 && mangled(a.Name()) {
			continue
		}
		for _, s := range a.Names {
			if m := numbered.FindStringSubmatch(s.Name); m != nil && !s.Global && !IsLiteral(s.Name) {
				f.rename(s, m[1]+"@") // nothing tells which one it is
			}
		}
	}
	f.memory, f.Const = map[string]*Sym{}, map[string]bool{}
	for _, v := range vars {
		if at, ok := f.Vars[v.name]; ok && at == Gone { // of another function that isn't known
			continue
		}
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

// threadLocal finds a variable that the debug information has no place for: gcc doesn't write
// those of thread-locals for arm64.
func (f *File) threadLocal(name string) (one *Sym) {
	if !f.arm64 {
		return nil
	}
	in := fmt.Sprint(len(name), name)
	for _, a := range f.Atoms {
		if a.Kind != TLS || len(a.Names) == 0 {
			continue
		}
		if n := a.Name(); n != name && (!isOf(n, name) || mangled(n) && !strings.HasSuffix(n, in)) {
			continue
		}
		if one != nil {
			return nil
		}
		one = a.Names[0]
	}
	return one
}

// merged matches the variables that clang makes of a file's static ones, for
// arm64 macOS with -O3.
var merged = regexp.MustCompile(`^__MergedGlobals(\.\d+)?$`)

type mergedPart struct {
	name      string
	off, size uint64
}

// further returns how far behind an address a variable of that size begins, and
// how many bytes it has there. An offset that can't be right stands for places
// that say something else.
func further(loc []byte, size uint64) (off, bytes uint64) {
	if len(loc) == 0 {
		return 0, size
	}
	loc = loc[min(1+operand(loc[0], loc[1:]), len(loc)):]
	if len(loc) > 0 && loc[0] == 0x23 { // DW_OP_plus_uconst
		v, n := readULEB(loc[1:])
		off, loc = v, loc[1+n:]
	}
	if len(loc) == 0 {
		return off, size
	} else if len(loc) > 1 && loc[0] == 0x94 { // DW_OP_deref_size
		return off, uint64(loc[1])
	}
	return 1 << 40, size
}

// contents says what is in a merged variable, or nothing if that isn't clear.
func contents(in []mergedPart, size uint64) string {
	slices.SortFunc(in, func(a, b mergedPart) int { return cmp.Or(cmp.Compare(a.off, b.off), cmp.Compare(a.name, b.name)) })
	var sb strings.Builder
	at := uint64(0)
	for _, m := range append(in, mergedPart{off: size}) {
		if m.off < at || m.off-at >= 8 { // the guard of a static has 8 bytes and no name
			return ""
		}
		if m.size > 0 {
			fmt.Fprintf(&sb, "%s+%d:%d,", m.name, m.off, m.size)
		}
		at = m.off + m.size
	}
	return strings.TrimSuffix(sb.String(), ",")
}

// Lookup returns what Vars has for a variable. If clang left its function out and
// nothing of the function has memory, only the variable's own name is known.
func (f *File) Lookup(variable string) (key string, ok bool) {
	if _, ok := f.Vars[variable]; ok {
		return variable, true
	}
	name, _, _ := strings.Cut(variable[strings.LastIndex(variable, ":")+1:], "#")
	key = unknown + "::" + name
	_, ok = f.Vars[key]
	return key, ok && strings.Contains(variable, "::")
}

// clang gives a function that it inlines everywhere a second entry for its static
// variables, and that has no name. eachVariable adds a number.
const unknown = "?"

func nameless(scope string) bool { return strings.HasPrefix(scope, unknown) }

// isOf reports whether a symbol, without the compiler's numbers, can be that of a
// variable. A pointer to the variable has the same address in the debug information.
func isOf(symbol, variable string) bool {
	name := numbers.ReplaceAllString(symbol, "")
	return mangled(symbol) || name == variable || name == "_"+variable || strings.HasSuffix(name, "."+variable)
}

var numbers = regexp.MustCompile(`(\.\d+)+$`)

func mangled(symbol string) bool { return strings.HasPrefix(strings.TrimLeft(symbol, "_"), "Z") }

// around returns the function that a static variable is in, from a symbol of it.
func (f *File) around(symbol, variable string) string {
	if at := strings.Index(symbol, "ZZ"); at >= 0 && strings.Trim(symbol[:at], "_") == "" {
		symbol, _, _ = strings.Cut(symbol[at+1:], ".") // a part of it
		shared, _ := Static("_Z" + symbol)
		if fn, ok := strings.CutSuffix(shared, fmt.Sprint("E", len(variable), variable)); ok {
			return "_" + fn[2:]
		}
		return ""
	}
	fn, rest, _ := strings.Cut(symbol, ".")
	if v, _, _ := strings.Cut(rest, "."); v != variable {
		return ""
	}
	if f.MachO {
		fn = strings.TrimPrefix(fn, "_")
	}
	return fn
}

// nameInFunction gives a variable that the compiler numbered, or a part of it, the
// name that it has without optimisation: nameStatics gives it that. n says which
// of the function's variables of this name it is.
func (f *File) nameInFunction(a *Atom, fn, variable string, n int, part string) {
	for _, s := range a.Names {
		if s.Global || s.Raw != "" {
			continue
		}
		name := variable + "@" + fn
		if raw, _, _ := strings.Cut(s.Name, "."); raw == fn || f.MachO && raw == "_"+fn { // clang
			if n--; n == 0 {
				continue
			}
			name = raw + "." + variable + "@" + raw
		} else if m := numbered.FindStringSubmatch(s.Name); m == nil || m[1] != variable {
			continue
		}
		if n > 1 {
			name += fmt.Sprint("#", n)
		}
		f.rename(s, name+part)
	}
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
			if decl, _ := e.Val(dwarf.AttrDeclaration).(bool); decl {
				r.SkipChildren()
				continue
			}
			if n != "" {
				function(e, n)
			} else if at, ok := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset); ok { // its own copy of what is also inlined
				o := d.Reader()
				o.Seek(at)
				if of, err := o.Next(); err == nil && of != nil {
					n = named(d, of)
				}
			}
			if n == "" {
				scope, n = "", fmt.Sprint(unknown, e.Offset)
			}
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
		if loc, _ := e.Val(dwarf.AttrLocation).([]byte); scope != "" && !nameless(scope) && len(loc) > 0 {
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

func windowsDebug(b []byte) (*dwarf.Data, error) {
	o, err := coff.Read(b)
	if err != nil {
		return nil, err
	}
	i, err := codeview.Object(o)
	if err == nil && i.Data == nil {
		err = errors.New("no debug information")
	}
	if err != nil {
		return nil, err
	}
	return i.Data, nil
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
	if coff.Is(b) {
		return windowsDebug(b)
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
// expression is just an address, whole is what is there. refs is all that it uses.
func (p *places) location(loc []byte, from, base uint64) (text func() string, whole *Atom, refs []*Sym) {
	var sb strings.Builder
	add := func(r Reloc) {
		s := &Sym{Off: uint64(r.Add)}
		if r.Sym != nil {
			s.Name, s.Atom, s.Off = r.Sym.Name, r.Sym.Atom, s.Off+r.Sym.Off
		}
		refs = append(refs, s)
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
		return func() string { return Gone }, nil, nil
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
	}, whole, refs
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
