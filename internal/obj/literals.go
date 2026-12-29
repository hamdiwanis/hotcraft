package obj

import (
	"bytes"
	"cmp"
	"debug/dwarf"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// compound matches the compilers' names of C's compound literals that have
// memory of their own, as in int *p = (int[]){1, 2}. They only have a number.
var compound = regexp.MustCompile(`^_?(__compound_literal|\.compoundliteral)(\.\d+)*$`)

// IsLiteral reports whether a name is that of a compound literal. One that a
// variable leads to is called after it: *devs[1].total.
func IsLiteral(name string) bool { return strings.HasPrefix(name, "*") || compound.MatchString(name) }

func literalAt(a *Atom) bool { return compoundAt(a) || isTemp(a) }

func compoundAt(a *Atom) bool {
	return a != nil && a.Kind != Text && len(a.Names) > 0 && !a.Names[0].Global && IsLiteral(a.Name())
}

// Rows are the elements of an array that leads to compound literals.
type Rows struct {
	Fixed bool // the program can't change the array
	Rows  [][]Cell
}

// Cell is a member of an element.
type Cell struct {
	Off     int64
	Content string
	Text    bool
	Memory  bool // it leads to a compound literal that can change
}

type namer struct {
	*File
	roots []root
	named map[*Atom]bool // temporary objects
}

type root struct {
	atom  *Atom
	name  string
	t     dwarf.Type
	fixed bool // the program can't change what leads to it

	file, line int64
}

// nameLiterals calls compound literals after what leads to them, and notes the
// arrays among that. Temporary objects keep their names, as other files can use
// those: Temps says what leads to them.
func (f *File) nameLiterals(b []byte) error {
	f.Rows, f.Temps = map[string]*Rows{}, map[string]string{}
	if !slices.ContainsFunc(f.Atoms, literalAt) {
		return nil
	}
	temps := slices.ContainsFunc(f.Atoms, isTemp)
	if temps {
		b = referring(b)
	}
	d, err := debugInfo(b)
	if err != nil {
		return nil // the literals keep their numbers
	}
	l := namer{File: f, named: map[*Atom]bool{}}
	var unstored []root
	r, base, depth := d.Reader(), uint64(8), 0
	for {
		e, err := r.Next()
		if err != nil {
			return err
		}
		if e == nil {
			break
		}
		if e.Tag == dwarf.TagCompileUnit {
			if v, ok := e.Val(dwarf.AttrAddrBase).(int64); ok {
				base = uint64(v)
			}
			continue
		}
		if e.Tag == 0 {
			depth--
			continue
		}
		if temps && e.Children && (e.Tag == dwarf.TagNamespace || e.Tag == dwarf.TagSubprogram || e.Tag == dwarf.TagLexDwarfBlock) {
			depth++
			continue
		}
		r.SkipChildren()
		if e.Tag != dwarf.TagVariable {
			continue
		}
		v := root{t: typeOf(d, e)}
		v.name, _ = e.Val(dwarf.AttrName).(string)
		v.file, _ = e.Val(dwarf.AttrDeclFile).(int64)
		v.line, _ = e.Val(dwarf.AttrDeclLine).(int64)
		loc, _ := e.Val(dwarf.AttrLocation).([]byte)
		_, v.atom, _ = f.places.location(loc, uint64(e.Offset), base)
		if declared, _ := e.Val(dwarf.AttrDeclaration).(bool); declared || v.t == nil || v.name == "" && v.atom == nil {
			continue
		}
		switch {
		case v.atom != nil && v.atom.Name() != "" && !literalAt(v.atom):
			v.name = v.atom.Name()
			if f.MachO {
				v.name = strings.TrimPrefix(v.name, "_")
			}
			v.fixed = v.atom.Kind == ROData
			l.roots = append(l.roots, v)
		case len(loc) == 0 && depth == 0:
			unstored = append(unstored, v)
		}
	}
	for _, r := range slices.Clone(l.roots) { // follow adds the literals
		l.follow(r)
	}
	l.nameUnstored(unstored)
	for _, r := range l.roots {
		l.rows(r, r.t, r.name, 0)
	}
	return nil
}

func (l *namer) follow(r root) {
	for _, to := range r.atom.Relocs {
		if to.Kind == Abs64 && literalAt(to.Sym.Atom) {
			path, leaf := member(r.t, int64(to.Off))
			l.name(to.Sym.Atom, r.name+path, leaf, r.fixed)
		}
	}
}

// nameUnstored is for pointers that the compiler left out of the object, as
// they never change. If each has a literal, and none of those leads to more
// that could be left out too, gcc's numbers say which: they follow the source.
// clang's follow the first use, so there it must be only one.
func (l *namer) nameUnstored(unstored []root) {
	var left []*Atom
	inner := map[*Atom]bool{}
	for _, a := range l.Atoms {
		if compoundAt(a) {
			for _, r := range a.Relocs {
				inner[r.Sym.Atom] = true
			}
		}
	}
	for _, a := range l.Atoms {
		if compoundAt(a) && a.Names[0].Raw == "" && !inner[a] {
			left = append(left, a)
		}
	}
	if len(left) != len(unstored) || len(left) > 1 && !strings.Contains(left[0].Name(), "__compound") {
		return
	}
	slices.SortFunc(unstored, func(a, b root) int { return cmp.Compare(a.line, b.line) })
	slices.SortFunc(left, func(a, b *Atom) int { return cmp.Compare(number(a), number(b)) })
	for i, v := range unstored {
		p, ok := plain(v.t).(*dwarf.PtrType)
		if !ok || l.optimised && pointers(p.Type) || v.file != unstored[0].file || i > 0 && v.line == unstored[i-1].line {
			return
		}
	}
	for i, v := range unstored {
		l.name(left[i], v.name, v.t, false)
	}
}

func number(literal *Atom) int {
	n := literal.Name()
	i, _ := strconv.Atoi(n[strings.LastIndex(n, ".")+1:])
	return i
}

// pointers reports whether a value can lead to something else.
func pointers(t dwarf.Type) bool {
	switch u := plain(t).(type) {
	case *dwarf.PtrType:
		return true
	case *dwarf.ArrayType:
		return pointers(u.Type)
	case *dwarf.StructType:
		return slices.ContainsFunc(u.Field, func(m *dwarf.StructField) bool { return pointers(m.Type) })
	}
	return false
}

func (l *namer) name(a *Atom, path string, pointer dwarf.Type, fixed bool) {
	switch {
	case l.named[a]:
		return
	case isTemp(a):
		if l.named[a] = true; fixed {
			l.Temps[a.Name()] = path
		}
	case a.Names[0].Raw != "" || l.Defs["*"+path] != nil:
		return
	default:
		l.rename(a.Names[0], "*"+path)
	}
	if p, ok := plain(pointer).(*dwarf.PtrType); ok {
		if size := p.Type.Size(); size > 0 {
			r := root{atom: a, name: "(*" + path + ")", t: &dwarf.ArrayType{Type: p.Type, Count: int64(a.Size) / size}, fixed: fixed}
			l.roots = append(l.roots, r)
			l.follow(r)
		}
	}
}

// rows notes the arrays in a value that lead to literals.
func (l *namer) rows(r root, t dwarf.Type, path string, off int64) {
	leads := slices.ContainsFunc(within(r.atom, off, t.Size()), func(to Reloc) bool { return writable(to.Sym.Atom, 0) })
	if !leads {
		return
	}
	switch u := plain(t).(type) {
	case *dwarf.ArrayType:
		size := u.Type.Size()
		if size <= 0 {
			return
		}
		out := &Rows{Fixed: r.atom.Kind == ROData}
		for i := range u.Count {
			out.Rows = append(out.Rows, l.cells(nil, r.atom, u.Type, off+i*size, 0))
			l.rows(r, u.Type, fmt.Sprintf("%s[%d]", path, i), off+i*size)
		}
		l.Rows[path] = out
	case *dwarf.StructType:
		if u.Kind != "union" {
			for _, m := range u.Field {
				l.rows(r, m.Type, path+"."+m.Name, off+m.ByteOffset)
			}
		}
	}
}

func (l *namer) cells(out []Cell, a *Atom, t dwarf.Type, off, in int64) []Cell {
	text, pointer := false, false
	switch u := plain(t).(type) {
	case *dwarf.StructType:
		if u.Kind != "union" {
			if base := u.Size(); len(u.Field) == 0 || u.Field[0].ByteOffset > 0 {
				if len(u.Field) > 0 {
					base = u.Field[0].ByteOffset
				}
				out = append(out, l.cell(a, off, in, base))
			}
			for _, m := range u.Field {
				out = l.cells(out, a, m.Type, off+m.ByteOffset, in+m.ByteOffset)
			}
			return out
		}
	case *dwarf.ArrayType:
		if text = isChar(u.Type); !text && u.Type.Size() > 0 {
			for i := range u.Count {
				out = l.cells(out, a, u.Type, off+i*u.Type.Size(), in+i*u.Type.Size())
			}
			return out
		}
	case *dwarf.PtrType:
		pointer = isChar(u.Type)
	}
	c := l.cell(a, off, in, t.Size())
	c.Text = text || pointer && !c.Memory && len(within(a, off, t.Size())) > 0
	return append(out, c)
}

func (l *namer) cell(a *Atom, off, in, size int64) Cell {
	size = max(size, 0)
	return Cell{Off: in, Content: l.content(a, off, size, 0),
		Memory: slices.ContainsFunc(within(a, off, size), func(r Reloc) bool { return writable(r.Sym.Atom, 0) })}
}

// within returns what a part of an atom refers to.
func within(a *Atom, off, size int64) []Reloc {
	at := func(off int64) int {
		i, _ := slices.BinarySearchFunc(a.Relocs, off, func(r Reloc, off int64) int { return cmp.Compare(int64(r.Off), off) })
		return i
	}
	return a.Relocs[at(off):at(off+max(size, 0))]
}

const deep = 8 // literals may lead to each other in a circle

// writable reports whether an atom is a literal that can change, or leads to one.
func writable(a *Atom, depth int) bool {
	return literalAt(a) && (a.Kind != ROData || depth < deep && slices.ContainsFunc(a.Relocs, func(r Reloc) bool { return writable(r.Sym.Atom, depth+1) }))
}

// content describes a part of a variable's initial value, without the names of
// what has none in the source.
func (l *namer) content(a *Atom, off, size int64, depth int) string {
	b := make([]byte, size)
	if off < int64(len(a.Data)) {
		copy(b, a.Data[off:])
	}
	var out strings.Builder
	for _, r := range within(a, off, size) {
		clear(b[int64(r.Off)-off : min(int64(r.Off)-off+8, size)])
		t := r.Sym.Atom
		at := int64(r.Sym.Off) + r.Add
		switch {
		case t == nil:
			fmt.Fprintf(&out, "%s+%d ", r.Sym.Name, r.Add)
		case literalAt(t) && depth < deep:
			fmt.Fprintf(&out, "{%s}+%d ", l.content(t, 0, int64(t.Size), depth+1), at)
		case t.Name() != "" && !literalAt(t):
			fmt.Fprintf(&out, "%s+%d ", t.Name(), at)
		case at >= 0 && at < int64(len(t.Data)):
			s, _, _ := bytes.Cut(t.Data[at:], []byte{0})
			fmt.Fprintf(&out, "%q ", s)
		}
	}
	return out.String() + string(b)
}

func isChar(t dwarf.Type) bool {
	switch plain(t).(type) {
	case *dwarf.CharType, *dwarf.UcharType:
		return true
	}
	return false
}

func typeOf(d *dwarf.Data, e *dwarf.Entry) dwarf.Type {
	at, ok := e.Val(dwarf.AttrType).(dwarf.Offset)
	if of, declared := e.Val(dwarf.AttrSpecification).(dwarf.Offset); !ok && declared {
		r := d.Reader()
		r.Seek(of)
		if e, err := r.Next(); err == nil && e != nil {
			at, ok = e.Val(dwarf.AttrType).(dwarf.Offset)
		}
	}
	if !ok {
		return nil
	}
	t, _ := d.Type(at)
	return t
}

func plain(t dwarf.Type) dwarf.Type {
	for {
		switch u := t.(type) {
		case *dwarf.TypedefType:
			t = u.Type
		case *dwarf.QualType:
			t = u.Type
		default:
			return t
		}
	}
}

// member returns the path to what is some bytes into a value, and its type.
func member(t dwarf.Type, off int64) (string, dwarf.Type) {
	switch u := plain(t).(type) {
	case *dwarf.ArrayType:
		if size := u.Type.Size(); size > 0 {
			rest, leaf := member(u.Type, off%size)
			return fmt.Sprintf("[%d]%s", off/size, rest), leaf
		}
	case *dwarf.StructType:
		for _, m := range u.Field {
			if in := off - m.ByteOffset; in >= 0 && in < m.Type.Size() {
				rest, leaf := member(m.Type, in)
				if m.Name != "" {
					rest = "." + m.Name + rest
				}
				return rest, leaf
			}
		}
	}
	if off != 0 {
		return fmt.Sprintf("+%d", off), nil
	}
	return "", t
}

// Remember adds what another version of the file had more of. The program still
// has the memory of those literals.
func (f *File) Remember(old *File) {
	for name, path := range old.Temps {
		if f.Temps[name] == "" {
			f.Temps[name] = path
		}
	}
	for path, was := range old.Rows {
		is := f.Rows[path]
		if is == nil {
			f.Rows[path] = was
		} else if len(is.Rows) < len(was.Rows) {
			f.Rows[path] = &Rows{Fixed: is.Fixed, Rows: slices.Concat(is.Rows, was.Rows[len(is.Rows):])}
		}
	}
}
