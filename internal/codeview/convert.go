package codeview

import (
	"cmp"
	"debug/dwarf"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A place tells what is at an offset in the symbols of a file: an address that nothing
// else has, and the name for the linker, if that is known.
type place func(off int) (at uint64, symbol string, ok bool)

// maker turns types and symbols into entries.
type maker struct {
	*table
	ids    *table
	unit   *die
	made   map[uint32]*die
	spaces map[*die]map[string]*die // namespaces, by what they are in
	bases  map[string]*die          // the kinds of numbers
	local  []local
	later  []func() error
	lines  map[uint32]source // where a class is
	index  func(file string) int
	part   bool // it's a part of a program: the types are those of all files
}

type source struct {
	file string
	line int64
}

func newMaker(types, ids *table) *maker {
	return &maker{table: types, ids: ids, unit: &die{tag: dwarf.TagCompileUnit}, made: map[uint32]*die{}, spaces: map[*die]map[string]*die{},
		bases: map[string]*die{}, lines: map[uint32]source{}}
}

// inFunction finds the function in the name that a class has for the linker, as in
// .?AUS@?1??f@@YAHH@Z@: what is between the question marks says in which block it is.
var inFunction = regexp.MustCompile(`^[^@]*@\?(?:\d|[A-P]+@)\?(\?.+)@$`)

// local is a class of a function.
type local struct {
	*die
	in, name string
}

// space returns what a name is in, and its last part.
func (m *maker) space(name string) (in *die, last string) {
	all := parts(name)
	in = m.unit
	for _, p := range all[:len(all)-1] {
		if block.MatchString(p) {
			continue
		}
		if m.spaces[in] == nil {
			m.spaces[in] = map[string]*die{}
		}
		s := m.spaces[in][p]
		if s == nil {
			s = in.add(dwarf.TagNamespace).named(unquoted(p))
			m.spaces[in][p] = s
		}
		in = s
	}
	return in, all[len(all)-1]
}

// unquoted writes a name as other compilers do: `anonymous namespace' is (anonymous namespace).
// It leaves out numbers, which change with any edit: those of lambdas and blocks.
func unquoted(name string) string {
	if strings.HasPrefix(name, "`anonymous") {
		return "(anonymous namespace)"
	}
	return lambdas.ReplaceAllString(blocks.ReplaceAllString(name, "$1"), "<lambda>")
}

var (
	block   = regexp.MustCompile(`^__l\d+$`)
	lambdas = regexp.MustCompile(`<lambda_[0-9a-f]+>`)
	blocks  = regexp.MustCompile(`(^|[^\w])(?:__l\d+::)+`)
)

// nameless reports whether a class got its name from the compiler.
func nameless(name string) bool {
	return lambda(name) || strings.HasPrefix(name, "<unnamed-") || strings.HasPrefix(name, "<anonymous-") || name == "__unnamed"
}

func lambda(name string) bool { return strings.HasPrefix(name, "<lambda_") }

// call returns the operator() that a lambda's class declares, if typ is the type of it.
func (m *maker) call(typ uint32, name string) (*die, error) {
	r := m.at(typ)
	if r == nil || r.kind != lfMFunction || !strings.HasPrefix(name, call) {
		return nil, nil
	}
	f := &fields{b: r.data}
	result, of := f.u32(), f.u32()
	if c, ok := m.class(of); !ok || f.cut || !lambda(last(c.name)) {
		return nil, nil
	}
	d, err := m.typ(of)
	if err != nil {
		return nil, err
	}
	for _, k := range d.kids {
		if k.tag == dwarf.TagSubprogram && slices.Contains(k.attrs, attr{dwarf.AttrName, call}) {
			return k, nil
		}
	}
	// A template isn't in the list.
	k := d.add(dwarf.TagSubprogram).named(call).set(dwarf.AttrDeclaration, true)
	return k, m.of(k, result)
}

const call = "operator()"

func last(name string) string {
	all := parts(name)
	return all[len(all)-1]
}

// typ returns the entry of a type, or nil for void.
func (m *maker) typ(i uint32) (*die, error) {
	i = m.whole(i)
	if d, ok := m.made[i]; ok {
		return d, nil
	}
	r := m.at(i)
	if r == nil {
		return m.simple(i)
	}
	f := &fields{b: r.data}
	wrap := func(tag dwarf.Tag, of uint32) (*die, error) {
		d := &die{tag: tag}
		m.made[i] = d
		m.unit.kids = append(m.unit.kids, d)
		return d, m.of(d, of)
	}
	switch r.kind {
	case lfModifier:
		of, flags := f.u32(), f.u16()
		const constant, volatile = 1, 2
		switch {
		case flags&(constant|volatile) == constant|volatile:
			d, err := wrap(dwarf.TagConstType, 0)
			if err != nil {
				return nil, err
			}
			in := m.unit.add(dwarf.TagVolatileType)
			d.attrs = append(d.attrs, attr{dwarf.AttrType, in})
			return d, m.of(in, of)
		case flags&volatile != 0:
			return wrap(dwarf.TagVolatileType, of)
		case flags&constant != 0:
			return wrap(dwarf.TagConstType, of)
		}
		return m.typ(of)
	case lfPointer:
		of, how := f.u32(), f.u32()
		const volatile, constant = 1 << 9, 1 << 10
		if how&(volatile|constant) != 0 && how>>5&7 != 1 && how>>5&7 != 4 {
			d := &die{tag: dwarf.TagConstType}
			if how&constant == 0 {
				d.tag = dwarf.TagVolatileType
			}
			m.made[i] = d
			m.unit.kids = append(m.unit.kids, d)
			p, err := m.pointer(of, how, f)
			if p != nil {
				m.unit.kids = append(m.unit.kids, p)
				d.set(dwarf.AttrType, p)
			}
			return d, err
		}
		p, err := m.pointer(of, how, f)
		if p != nil {
			m.made[i] = p
			m.unit.kids = append(m.unit.kids, p)
		}
		return p, err
	case lfArray:
		of := f.u32()
		f.u32()
		size := f.number()
		d, err := wrap(dwarf.TagArrayType, of)
		if err != nil {
			return nil, err
		}
		n := d.add(dwarf.TagSubrangeType)
		if one := m.size(of); one > 0 {
			n.set(dwarf.AttrCount, size/one)
		} else {
			n.set(dwarf.AttrCount, size) // of something that this file doesn't describe
		}
		return d, nil
	case lfProcedure, lfMFunction:
		d := &die{tag: dwarf.TagSubroutineType}
		m.made[i] = d
		m.unit.kids = append(m.unit.kids, d)
		return d, m.signature(d, i)
	case lfBitField: // only members have one
		return m.typ(f.u32())
	case lfVTShape:
		return wrap(dwarf.TagPointerType, 0)
	case lfClass, lfStructure, lfInterface, lfUnion, lfEnum:
		return m.classOf(i)
	}
	return nil, fmt.Errorf("the debug information has a type of an unknown kind (%#x)", r.kind)
}

// of gives an entry its type, unless that is void.
func (m *maker) of(d *die, i uint32) error {
	if i == 0 {
		return nil
	}
	t, err := m.typ(i)
	if err == nil && t != nil {
		d.set(dwarf.AttrType, t)
	}
	return err
}

func (m *maker) pointer(of, how uint32, f *fields) (*die, error) {
	d := &die{tag: dwarf.TagPointerType}
	d.set(dwarf.AttrByteSize, int64(how>>13&63))
	// What it leads to may lead back to it.
	m.later = append(m.later, func() error { return m.of(d, of) })
	switch how >> 5 & 7 {
	case 0:
	case 1:
		d.tag = dwarf.TagReferenceType
	case 4:
		d.tag = dwarf.TagRvalueReferenceType
	case 2, 3:
		d.tag = dwarf.TagPtrToMemberType
	default:
		return nil, fmt.Errorf("the debug information has an unknown kind of pointer (%#x)", how)
	}
	return d, nil
}

func (m *maker) simple(i uint32) (*die, error) {
	name, size, code, pointer, ok := simple(i)
	switch {
	case !ok:
		return nil, fmt.Errorf("the debug information has a type with an unknown number (%#x)", i)
	case pointer:
		d := m.unit.add(dwarf.TagPointerType).set(dwarf.AttrByteSize, int64(8))
		m.made[i] = d
		return d, m.of(d, i&0xff)
	case code == 0:
		return nil, nil
	}
	if d := m.bases[name]; d != nil {
		return d, nil
	}
	d := m.unit.add(dwarf.TagBaseType).named(name).set(dwarf.AttrEncoding, code).set(dwarf.AttrByteSize, size)
	m.bases[name] = d
	return d, nil
}

// signature writes what a function returns and gets.
func (m *maker) signature(d *die, i uint32) error {
	r := m.at(i)
	if r == nil || r.kind != lfProcedure && r.kind != lfMFunction {
		return nil // assembly code
	}
	f := &fields{b: r.data}
	result, this := f.u32(), uint32(0)
	if r.kind == lfMFunction {
		f.u32()
		this = f.u32()
	}
	f.u32() // how it's called, what kind it is, and the number of its parameters
	list := f.u32()
	m.later = append(m.later, func() error { return m.of(d, result) })
	get := func(i uint32) *die {
		p := d.add(dwarf.TagFormalParameter)
		m.later = append(m.later, func() error { return m.of(p, i) })
		return p
	}
	if this != 0 {
		get(this).set(dwarf.AttrArtificial, true)
	}
	args := m.at(list)
	if args == nil || args.kind != lfArgList {
		return nil
	}
	f = &fields{b: args.data}
	n := f.u32()
	for ; n > 0 && !f.cut; n-- {
		if i := f.u32(); i == 0 {
			d.add(dwarf.TagUnspecifiedParameters)
		} else {
			get(i)
		}
	}
	if f.cut {
		return errCut
	}
	return nil
}

// classOf writes a struct, class, union or enum, once.
func (m *maker) classOf(i uint32) (*die, error) {
	c, ok := m.class(i)
	if !ok {
		return nil, errCut
	}
	d := &die{tag: dwarf.TagStructType}
	m.made[i] = d
	all := parts(c.name)
	last := all[len(all)-1]
	if fn := inFunction.FindStringSubmatch(c.unique); fn != nil {
		m.local = append(m.local, local{d, fn[1], c.name})
	} else {
		in, _ := m.space(c.name)
		in.kids = append(in.kids, d)
	}
	switch c.kind {
	case lfClass, lfInterface:
		d.tag = dwarf.TagClassType
	case lfUnion:
		d.tag = dwarf.TagUnionType
	case lfEnum:
		d.tag = dwarf.TagEnumerationType
	}
	if !nameless(last) {
		d.named(unquoted(last))
	}
	if s, ok := m.lines[i]; ok {
		d.set(dwarf.AttrDeclFile, int64(m.index(s.file)+1)).set(dwarf.AttrDeclLine, s.line)
	}
	if c.declared {
		d.set(dwarf.AttrDeclaration, true)
		return d, nil
	}
	size := c.size
	if c.kind == lfEnum {
		size = m.size(c.under)
		m.later = append(m.later, func() error { return m.of(d, c.under) })
	}
	d.set(dwarf.AttrByteSize, size)
	if c.virtual {
		d.set(dwarf.AttrContainingType, d)
	}
	ms, err := m.members(c.list)
	if err != nil {
		return nil, err
	}
	for _, f := range ms {
		if err := m.member(d, c, f); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (m *maker) member(d *die, c class, f field) error {
	typed := func(k *die, i uint32) {
		m.later = append(m.later, func() error { return m.of(k, i) })
	}
	switch f.kind {
	case lfEnumerate:
		const long, integer = 0x12, 0x74
		if c.under == long || c.under == integer { // clang writes -1 as 0xffffffff
			f.off = int64(int32(f.off))
		}
		d.add(dwarf.TagEnumerator).named(f.name).set(dwarf.AttrConstValue, f.off)
	case lfBClass, lfVBClass, lfIVBClass:
		k := d.add(dwarf.TagInheritance).set(dwarf.AttrDataMemberLoc, f.off)
		if f.kind != lfBClass {
			k.set(dwarf.AttrVirtuality, int64(1))
		}
		typed(k, f.typ)
	case lfVFuncTab:
		typed(d.add(dwarf.TagMember).named("the virtual functions").set(dwarf.AttrDataMemberLoc, int64(0)).set(dwarf.AttrArtificial, true), f.typ)
	case lfMember:
		k := d.add(dwarf.TagMember).named(f.name)
		if r := m.at(f.typ); r != nil && r.kind == lfBitField {
			b := &fields{b: r.data}
			b.u32()
			bits, from := b.u8(), b.u8()
			k.set(dwarf.AttrBitSize, int64(bits)).set(dwarf.AttrDataBitOffset, 8*f.off+int64(from))
		} else {
			k.set(dwarf.AttrDataMemberLoc, f.off)
		}
		typed(k, f.typ)
	case lfStMember:
		typed(d.add(dwarf.TagMember).named(f.name).set(dwarf.AttrExternal, true).set(dwarf.AttrDeclaration, true), f.typ)
	case lfOneMethod:
		k := d.add(dwarf.TagSubprogram).named(f.name).set(dwarf.AttrDeclaration, true)
		if f.flags&byCompiler != 0 {
			k.set(dwarf.AttrArtificial, true)
		}
		if how := f.flags & methodKind; how != plain && how != static {
			k.set(dwarf.AttrVirtuality, int64(1))
		}
		return m.signature(k, f.typ)
	}
	return nil
}

// variable is one with an address, or a thread-local.
func (m *maker) variable(in *die, name string, typ uint32, at uint64, thread bool) error {
	d := in.add(dwarf.TagVariable).named(name)
	loc := le.AppendUint64([]byte{opAddr}, at)
	if thread {
		loc = append(le.AppendUint64([]byte{opConst8}, at), opTLS)
	}
	d.set(dwarf.AttrLocation, loc)
	return m.of(d, typ)
}

// symbols writes the functions and variables of a file, and the other names of types.
func (m *maker) symbols(b []byte, place place) (out []span, err error) {
	open := []*die{m.unit}
	names := map[string]bool{}
	err = records(b, func(r record) error {
		f := &fields{b: r.data}
		in := open[len(open)-1]
		switch r.kind {
		case sCompile3:
			m.compiler(f)
		case sLProc32, sGProc32, sLProc32ID, sGProc32ID, sLProc32DPC, sLProc32DPCID:
			f.take(12)
			size := f.u32()
			f.take(8)
			typ := f.u32()
			at, symbol, ok := place(r.at + len(r.data) - len(f.b))
			f.take(7)
			name := f.text()
			if r.kind == sLProc32ID || r.kind == sGProc32ID || r.kind == sLProc32DPCID {
				if typ, err = m.called(typ); err != nil {
					return err
				}
			}
			d := &die{tag: dwarf.TagSubprogram}
			if open = append(open, d); !ok {
				return nil // the linker left it out
			}
			to, last := m.space(name)
			to.kids = append(to.kids, d)
			d.named(unquoted(last)).set(dwarf.AttrLowpc, at).set(dwarf.AttrHighpc, at+uint64(size))
			if symbol != "" {
				d.set(dwarf.AttrLinkageName, symbol)
			}
			if of, err := m.call(typ, last); err != nil {
				return err
			} else if of != nil {
				d.set(dwarf.AttrSpecification, of)
			}
			out = append(out, span{at, at + uint64(size), d})
			return m.signature(d, typ)
		case sBlock32:
			open = append(open, in.add(dwarf.TagLexDwarfBlock))
		case sInlineSite, sInlineSite2, sThunk32, sWith32, sSepCode:
			open = append(open, &die{})
		case sEnd, sProcIDEnd, sInlineEnd:
			if len(open) == 1 {
				return errCut
			}
			open = open[:len(open)-1]
		case sLData32, sGData32, sLThread32, sGThread32:
			typ := f.u32()
			at, _, ok := place(r.at + 4)
			thread := r.kind == sLThread32 || r.kind == sGThread32
			if thread && m.part { // it counts from where the thread-locals begin
				at, ok = uint64(le.Uint32(r.data[4:])), true
			}
			f.take(6)
			name := f.text()
			if !ok || name == "" { // the linker left it out, or it's the table of a switch
				return nil
			}
			if in == m.unit {
				in, name = m.space(name)
			}
			return m.variable(in, name, typ, at, thread)
		case sUDT:
			typ, name := f.u32(), f.text()
			if c, ok := m.class(typ); ok && c.name == name || names[name] {
				return nil // the class itself
			}
			if in == m.unit {
				names[name] = true
				in, name = m.space(name)
			}
			d := in.add(dwarf.TagTypedef).named(name)
			m.later = append(m.later, func() error { return m.of(d, typ) })
		}
		return nil
	})
	return out, err
}

// called returns the type of a function that has a number of its own.
func (m *maker) called(id uint32) (uint32, error) {
	r := m.ids.at(id)
	if r == nil {
		return 0, nil
	}
	if r.kind != lfFuncID && r.kind != lfMFuncID {
		return 0, fmt.Errorf("the debug information has a function of an unknown kind (%#x)", r.kind)
	}
	f := &fields{b: r.data}
	f.u32()
	return f.u32(), nil
}

func (m *maker) compiler(f *fields) {
	const c, cxx = 0, 1
	lang := f.u32() & 0xff
	f.take(2)
	var front [4]uint16
	for i := range front {
		front[i] = f.u16()
	}
	f.take(8)
	made := f.text()
	if strings.HasPrefix(made, "Microsoft") {
		made = fmt.Sprintf("%s %d.%d.%d.%d", made, front[0], front[1], front[2], front[3])
	}
	m.unit.set(dwarf.AttrProducer, made)
	m.unit.set(dwarf.AttrLanguage, map[bool]int64{true: 0x21, false: 0x1d}[lang == cxx])
}

// span is the code of a function.
type span struct {
	from, to uint64
	of       *die
}

// udtLines notes where the classes are.
func (m *maker) udtLines(name func(r *record) (class uint32, s source, ok bool)) {
	for i := range m.ids.all {
		if of, s, ok := name(&m.ids.all[i]); ok {
			m.lines[m.whole(of)] = s
		}
	}
}

func (m *maker) finish(files []string, rows []row, spans []span) (*dwarf.Data, error) {
	// A class that no variable has the type of still has to be known.
	for i := range m.all {
		if m.part {
			break
		}
		i := firstType + uint32(i)
		if c, ok := m.class(i); ok && !c.declared && c.kind != lfEnum {
			if _, err := m.typ(i); err != nil {
				return nil, err
			}
		}
	}
	for len(m.later) > 0 {
		later := m.later
		m.later = nil
		for _, f := range later {
			if err := f(); err != nil {
				return nil, err
			}
		}
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		if a.at != b.at {
			return cmp.Compare(a.at, b.at)
		}
		return cmp.Compare(map[bool]int{true: 0, false: 1}[a.end], map[bool]int{true: 0, false: 1}[b.end])
	})
	for _, s := range spans {
		i, ok := slices.BinarySearchFunc(rows, s.from, func(r row, at uint64) int { return cmp.Compare(r.at, at) })
		for ; ok && i < len(rows) && rows[i].at == s.from && rows[i].end; i++ {
		}
		if ok && i < len(rows) && rows[i].at == s.from {
			s.of.set(dwarf.AttrDeclFile, int64(rows[i].file+1)).set(dwarf.AttrDeclLine, int64(rows[i].line))
		}
	}
	functions := map[string]*die{}
	for _, s := range spans {
		for _, a := range s.of.attrs {
			if a.name == dwarf.AttrLinkageName {
				functions[a.val.(string)] = s.of
			}
		}
	}
	for _, l := range m.local {
		in := functions[l.in]
		if in == nil {
			in, _ = m.space(l.name)
		}
		in.kids = append(in.kids, l.die)
	}
	m.unit.set(dwarf.AttrStmtList, lineTable{})
	return written(m.unit, lineProgram(files, rows))
}
